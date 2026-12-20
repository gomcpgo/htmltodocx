// Package dom turns a parsed HTML tree into the intermediate document model.
//
// It does the browser-like work: deciding what is a block and what is
// inline, collapsing white space, resolving styles, numbering lists and
// laying out table grids.
package dom

import (
	"bytes"
	"context"
	"math"
	"net/url"
	"strconv"
	"strings"
	"unicode"

	"golang.org/x/net/html"

	"github.com/gomcpgo/htmltodocx/internal/css"
	"github.com/gomcpgo/htmltodocx/internal/model"
)

// CSS modes.
const (
	CSSAll    = iota // <style>, linked stylesheets and style attributes
	CSSInline        // style attributes only
	CSSNone          // no CSS at all
)

// Options configures a conversion.
type Options struct {
	CSS        int
	BaseURL    *url.URL
	Load       func(ctx context.Context, url string) ([]byte, error)
	Warn       func(code, message string)
	TextWidth  int // width of the text area, twips
	TextHeight int // height of the text area, twips
	// Page, if set, is called once the stylesheets are read, with what
	// their @page rules ask for. It settles the page setup and returns the
	// text area, which replaces TextWidth and TextHeight.
	Page func(model.PageCSS) (textWidth, textHeight int)
	// NamedPage, if set, is called once for each named page in use, after
	// Page, with what its own @page rules ask for. It settles its setup and
	// returns its text area.
	NamedPage func(name string, pc model.PageCSS) (textWidth, textHeight int)
	// TOCLevels, if more than 0, adds a table of contents listing headings
	// of levels 1 to TOCLevels: in place of the first element marked
	// role="doc-toc", or else at the start.
	TOCLevels int
}

// maxDepth bounds recursion. The HTML parser already refuses documents nested
// more than 512 elements deep, so this is a second line of defence; content
// nested deeper is reduced to its text.
const maxDepth = 1024

type linkRef struct {
	url     string
	anchor  string
	tooltip string
}

// pendingNum is the marker of a list item, or the number of a heading or
// paragraph, until its first paragraph begins.
type pendingNum struct {
	id      int
	level   int
	left    int   // the indent of the item's text
	at      int   // where the marker stands
	implied bool  // the list level has these indents itself
	mark    *mark // a number made from CSS counters, instead of id and level
}

const (
	itemText = iota
	itemBreak
	itemImage
	itemBookmark
	itemBookmarkEnd
	itemTab
	itemNoteRef
	itemField
)

type item struct {
	kind  int
	text  []byte // text of a run, or the name of a bookmark
	pre   bool   // preformatted text: do not trim
	rp    model.RunProps
	link  *linkRef
	img   *model.Image
	note  int    // footnote id, for itemNoteRef
	field string // the code of a field, for itemField
}

type paraBuilder struct {
	props     model.ParaProps
	owner     int // the block element that made the paragraph
	items     []item
	bookmarks map[string]bool // those that began here, and have not ended
	mark      *mark
	// The font and size of the text where the paragraph began.
	font      string
	halfPt    int
	lastSpace bool // the next collapsible space would be redundant
	// spaceAfterBox is set when an inline-block box has just ended: if the
	// next text starts with a letter or digit, a space keeps the two apart.
	spaceAfterBox bool
	force         bool // keep the paragraph even if it ends up empty
}

// bctx is the context an element passes to its children. It is passed by
// value so each subtree gets its own copy.
type bctx struct {
	st        style
	paraStyle string
	align     string
	line      int
	firstLine int
	bidi      bool
	indent    int
	// indentRight is the right indent of paragraphs started here; avail is
	// reduced by the same amount.
	indentRight int
	shade       string
	border      *[4]model.Border // borders of the enclosing box, or nil
	tabs        []model.TabStop  // tab stops for paragraphs started here
	keepNext    bool
	keepLines   bool
	owner       int // the innermost block element, numbered by startBlock
	link        *linkRef
	listLevel   int       // -1 outside lists
	listIndent  int       // of the text of the list item around the content
	page        string    // the name of the page the content is on, or ""
	above       *markPart // the number of the list item around the content, or nil
	avail       int       // width available to content, twips
	depth       int
	tables      int // tables this content is nested in
}

type conv struct {
	ctx      context.Context
	opt      Options
	sheet    *css.Stylesheet
	matchBuf []css.Matched
	declBuf  []css.Decl // an element's declarations in cascade order
	varBytes int        // bytes produced by var() substitution so far
	rootPt   float64
	doc      *model.Document

	sink             *[]model.Block
	para             *paraBuilder
	pendingNum       *pendingNum
	pendingBookmarks []string
	tocPlaced        bool // the table of contents has replaced a marker
	// notes are the footnotes that references point at, by id; notesGone
	// holds the notes and notes sections that leave the body.
	notes        map[string]*noteInfo
	notesGone    map[*html.Node]bool
	noteRefs     map[*html.Node]*noteInfo // footnote references, with their notes
	inNote       bool                     // converting a footnote's text, or a header's
	pendingBreak bool
	// spaceBefore says that a browser would leave space between the block
	// written last and the next one: a margin, or a flex or grid row gap.
	spaceBefore bool
	// carry is inline content held for the start of the next paragraph: a
	// badge or number that comes before a block in a flex row.
	carry []item
	// Vertical margins (margins.go): the top margins waiting for the next
	// block, the element that set the innermost of them, and the margins
	// recorded for every block.
	blockSeq    int
	marginTop   vmargin
	marginTopBy int
	edges       map[model.Block]*blockEdges

	// Sections (page.go): the one being written, the first of its blocks,
	// the element that started it, the text areas of the plain page and of
	// the named pages, and where the headers and footers came from.
	section     *model.Section
	sectionFrom int
	sectionBy   *html.Node
	plainArea   [2]int
	pageAreas   map[string][2]int
	headerSrc   map[*model.Header]headerSource
	headerAgain map[headerKey]*model.Header

	ids        map[string]bool   // every id and anchor name in the document
	refs       map[string]bool   // fragments that some link points at
	bookmarks  map[string]string // id to bookmark name
	usedNames  map[string]bool
	bookmarked map[string]bool
	nameSeq    map[string]int // next suffix to try for a bookmark base name
	schemes    map[model.NumScheme]*model.NumScheme
	bulletNums map[*model.NumScheme]int
	lastLists  map[int]*list // the numbered list before, by level
	marks      map[*model.Paragraph]*mark
	images     map[string]*imageEntry
	imageData  map[[32]byte]*model.ImageData
	warned     map[string]bool
	counters   map[string][]counter // CSS counters by name, outermost first
	counterSeq int                  // ids given to counters so far
	// continued is the list that goes on from the one before it, while it is
	// converted, and ended the counters whose scope has ended, for its use.
	continued  *html.Node
	ended      map[string]counter
	quoteDepth int
	// generatedBytes counts text produced by ::before and ::after.
	generatedBytes int
	rasterPixels   int // pixels rendered for SVG fallback images
	base           *url.URL
	elements       int
	stopped        bool
}

// Convert builds the document model for the HTML tree under root.
func Convert(ctx context.Context, root *html.Node, opt Options) (*model.Document, error) {
	c := &conv{
		ctx:         ctx,
		opt:         opt,
		rootPt:      model.BaseSizePt,
		doc:         &model.Document{},
		ids:         map[string]bool{},
		refs:        map[string]bool{},
		bookmarks:   map[string]string{},
		usedNames:   map[string]bool{},
		nameSeq:     map[string]int{},
		bookmarked:  map[string]bool{},
		schemes:     map[model.NumScheme]*model.NumScheme{},
		bulletNums:  map[*model.NumScheme]int{},
		lastLists:   map[int]*list{},
		marks:       map[*model.Paragraph]*mark{},
		counters:    map[string][]counter{},
		ended:       map[string]counter{},
		images:      map[string]*imageEntry{},
		imageData:   map[[32]byte]*model.ImageData{},
		warned:      map[string]bool{},
		edges:       map[model.Block]*blockEdges{},
		base:        opt.BaseURL,
		section:     &model.Section{},
		pageAreas:   map[string][2]int{},
		headerSrc:   map[*model.Header]headerSource{},
		headerAgain: map[headerKey]*model.Header{},
	}
	c.doc.Sections = []*model.Section{c.section}
	c.sink = &c.doc.Blocks
	c.prepass(root)
	c.findNotes(root)
	if opt.Page != nil {
		c.opt.TextWidth, c.opt.TextHeight = opt.Page(c.pageCSS())
		opt = c.opt
	}
	c.plainArea = [2]int{opt.TextWidth, opt.TextHeight}

	bc := bctx{
		st:        style{emPt: model.BaseSizePt},
		listLevel: -1,
		avail:     opt.TextWidth,
	}
	c.children(root, bc)
	c.flushPara()
	if opt.TOCLevels > 0 && !c.tocPlaced {
		c.doc.Blocks = append([]model.Block{&model.TOC{Levels: opt.TOCLevels}}, c.doc.Blocks...)
	}
	if len(c.pendingBookmarks) > 0 {
		c.ensurePara(&bc)
		c.para.force = true
		c.flushPara()
	}
	c.spaceBlocks(c.doc.Blocks)
	c.sectionHeaders()
	c.number()
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	return c.doc, nil
}

func (c *conv) warn(code, msg string) {
	if c.opt.Warn == nil {
		return
	}
	key := code + "\x00" + msg
	if c.warned[key] {
		return
	}
	c.warned[key] = true
	c.opt.Warn(code, msg)
}

// walkTree visits every node under root without recursion. fn returns false
// to skip a node's children.
func walkTree(root *html.Node, fn func(*html.Node) bool) {
	n := root
	for n != nil {
		if fn(n) && n.FirstChild != nil {
			n = n.FirstChild
			continue
		}
		for n != root && n.NextSibling == nil {
			n = n.Parent
			if n == nil {
				return
			}
		}
		if n == root {
			return
		}
		n = n.NextSibling
	}
}

func textContent(root *html.Node) string {
	var b strings.Builder
	walkTree(root, func(n *html.Node) bool {
		if n.Type == html.TextNode {
			b.WriteString(n.Data)
		}
		return true
	})
	return b.String()
}

func fragmentID(href string) string {
	frag := href[1:]
	if u, err := url.PathUnescape(frag); err == nil {
		frag = u
	}
	return frag
}

// prepass collects what the main walk needs to know up front: metadata,
// stylesheets, every id, and which ids are link targets.
func (c *conv) prepass(root *html.Node) {
	var sheets []string
	walkTree(root, func(n *html.Node) bool {
		if n.Type != html.ElementNode {
			return true
		}
		if id := attr(n, "id"); id != "" {
			c.ids[id] = true
		}
		switch n.Data {
		case "html":
			c.doc.Meta.Lang = strings.TrimSpace(attr(n, "lang"))
		case "title":
			if n.Namespace == "" && c.doc.Meta.Title == "" {
				c.doc.Meta.Title = strings.Join(strings.Fields(textContent(n)), " ")
			}
			return false
		case "base":
			if c.base == nil {
				if u, err := url.Parse(strings.TrimSpace(attr(n, "href"))); err == nil && u.IsAbs() {
					c.base = u
				}
			}
		case "meta":
			content := strings.TrimSpace(attr(n, "content"))
			switch strings.ToLower(attr(n, "name")) {
			case "author":
				c.doc.Meta.Author = content
			case "description":
				c.doc.Meta.Description = content
			case "keywords":
				c.doc.Meta.Keywords = content
			case "subject":
				c.doc.Meta.Subject = content
			}
		case "a":
			if name := attr(n, "name"); name != "" {
				c.ids[name] = true
			}
			if href := strings.TrimSpace(attr(n, "href")); len(href) > 1 && href[0] == '#' && !isBackLink(n) {
				c.refs[fragmentID(href)] = true
			}
		case "style":
			if c.opt.CSS == CSSAll && css.MediaMatches(attr(n, "media")) {
				sheets = append(sheets, textContent(n))
			}
			return false
		case "link":
			if c.opt.CSS == CSSAll && c.opt.Load != nil && isStylesheetLink(n) {
				if text, ok := c.loadStylesheet(attr(n, "href")); ok {
					sheets = append(sheets, text)
				}
			}
		case "script", "template":
			return false
		}
		return true
	})
	if len(sheets) > 0 {
		c.sheet = css.NewStylesheet()
		for _, s := range sheets {
			c.sheet.Add(s)
		}
	}
}

func isStylesheetLink(n *html.Node) bool {
	for _, rel := range strings.Fields(strings.ToLower(attr(n, "rel"))) {
		if rel == "stylesheet" {
			return css.MediaMatches(attr(n, "media")) && strings.TrimSpace(attr(n, "href")) != ""
		}
	}
	return false
}

func (c *conv) loadStylesheet(href string) (string, bool) {
	target, ok := c.resolve(href)
	if !ok {
		return "", false
	}
	data, err := c.opt.Load(c.ctx, target)
	if err != nil {
		c.warn("stylesheet", "could not load stylesheet "+shorten(href)+": "+err.Error())
		return "", false
	}
	return string(data), true
}

// resolve makes a resource reference absolute when a base URL is known.
func (c *conv) resolve(ref string) (string, bool) {
	ref = strings.TrimSpace(ref)
	if ref == "" {
		return "", false
	}
	if c.base == nil {
		return ref, true
	}
	u, err := url.Parse(ref)
	if err != nil {
		return "", false
	}
	return c.base.ResolveReference(u).String(), true
}

func shorten(s string) string {
	if len(s) > 80 {
		return s[:77] + "..."
	}
	return s
}

func (c *conv) children(n *html.Node, bc bctx) {
	for ch := n.FirstChild; ch != nil; ch = ch.NextSibling {
		switch ch.Type {
		case html.TextNode:
			c.text(ch.Data, &bc)
		case html.ElementNode:
			c.element(ch, bc)
		}
	}
}

// blockTags are the elements that start a new block by default.
var blockTags = map[string]bool{
	"html": true, "body": true, "address": true, "article": true, "aside": true,
	"blockquote": true, "center": true, "dd": true, "details": true, "dialog": true,
	"div": true, "dl": true, "dt": true, "fieldset": true, "figcaption": true,
	"figure": true, "footer": true, "form": true, "header": true, "hgroup": true,
	"legend": true, "li": true, "main": true, "nav": true, "p": true,
	"section": true, "summary": true, "search": true, "caption": true,
	"tr": true, "td": true, "th": true, "thead": true, "tbody": true, "tfoot": true,
	"optgroup": true, "option": true, "noscript": true,
}

// skipTags are elements with nothing to show in a document.
var skipTags = map[string]bool{
	"head": true, "script": true, "style": true, "template": true, "title": true,
	"meta": true, "link": true, "base": true, "iframe": true, "object": true,
	"embed": true, "video": true, "audio": true, "canvas": true, "map": true,
	"area": true, "datalist": true, "select": true, "textarea": true, "source": true,
	"track": true, "param": true, "col": true, "colgroup": true, "noframes": true,
	"frameset": true, "frame": true, "wbr": true, "progress": true, "meter": true,
}

func (c *conv) element(n *html.Node, bc bctx) {
	if c.stopped {
		return
	}
	c.elements++
	if c.elements&0xff == 0 && c.ctx.Err() != nil {
		c.stopped = true
		return
	}
	tag := n.Data
	if n.Namespace != "" {
		c.foreign(n, bc)
		return
	}
	if (tag == "header" || tag == "footer") && hasAttr(n, "hidden") {
		c.pageHeader(n, bc)
		return
	}
	if skipTags[tag] || hasAttr(n, "hidden") {
		return
	}
	if tag == "dialog" && !hasAttr(n, "open") {
		return
	}
	if c.notesGone[n] && !c.inNote {
		return // a footnote, or a section of them, that moved to the footnotes
	}
	if c.opt.TOCLevels > 0 && !c.tocPlaced && isTOCMarker(n) {
		// The table of contents replaces the page's own, once.
		c.tocPlaced = true
		c.flushCarry(&bc)
		c.flushPara()
		c.appendBlock(&model.TOC{Levels: c.opt.TOCLevels}, 0)
		return
	}
	bc.depth++
	if bc.depth > maxDepth {
		c.warn("depth", "content nested too deeply was reduced to plain text")
		c.text(textContent(n), &bc)
		return
	}

	st, bx := c.computeStyle(n, &bc.st)
	if bx.display == "none" {
		return
	}
	c.followPage(n, &bc, bx.page)
	if bx.hasCounters() {
		if carriesOn(n) {
			c.keepCounters(&bx)
		}
		c.applyCounters(n, n.Parent, &bx)
	}

	switch tag {
	case "br":
		c.lineBreak(&bc)
	case "img":
		c.image(n, bc, st, bx)
	case "hr":
		c.flushCarry(&bc)
		c.flushPara()
		if bx.breakBefore {
			c.pendingBreak = true
		}
		c.startBlock(&bc, &bx)
		c.appendBlock(&model.HorizontalRule{IndentLeft: bc.indent}, bc.owner)
		c.endBlock(&bc, &bx)
	case "table":
		c.table(n, bc, st, bx)
	case "ul", "ol", "menu", "dir":
		c.list(n, bc, st, bx)
	case "h1", "h2", "h3", "h4", "h5", "h6":
		c.block(n, bc, st, bx, blockOpts{style: model.StyleHeadingPrefix + tag[1:], bookmark: true})
	case "pre", "listing", "xmp", "plaintext":
		c.block(n, bc, st, bx, blockOpts{style: model.StyleSourceCode, pre: true})
	case "blockquote":
		c.block(n, bc, st, bx, blockOpts{style: model.StyleQuote, indent: 720})
	case "dt":
		c.block(n, bc, st, bx, blockOpts{style: model.StyleDefinitionTerm, keepNext: true})
	case "dd":
		c.block(n, bc, st, bx, blockOpts{indent: 720})
	case "figure":
		c.block(n, bc, st, bx, blockOpts{keepNext: true})
	case "figcaption", "caption":
		bc.keepNext = false
		c.block(n, bc, st, bx, blockOpts{style: model.StyleCaption})
	case "a":
		if isBackLink(n) {
			return
		}
		if ni := c.noteRefs[n]; ni != nil && !c.inNote {
			c.noteRef(n, ni, bc, st)
			return
		}
		if name := attr(n, "name"); name != "" && c.refs[name] {
			c.bookmark(name)
		}
		if ref := c.linkTarget(n); ref != nil {
			bc.link = ref
		}
		c.generic(n, bc, st, bx, false)
	case "q":
		c.generic(n, bc, st, bx, true)
	case "input":
		if strings.EqualFold(attr(n, "type"), "checkbox") {
			bc.st = st
			box := "☐ "
			if hasAttr(n, "checked") {
				box = "☒ "
			}
			c.ensurePara(&bc)
			c.addText(box, &bc, true)
			c.para.lastSpace = true
		}
	case "button":
		c.generic(n, bc, st, bx, false)
	case "span":
		if code := fieldCodes[attr(n, "data-field")]; code != "" {
			c.field(code, n, bc, st)
			return
		}
		c.generic(n, bc, st, bx, false)
	default:
		c.generic(n, bc, st, bx, false)
	}
}

// generic handles an element with no special behaviour, as a block or inline
// box according to its tag and display value.
func (c *conv) generic(n *html.Node, bc bctx, st style, bx box, quote bool) {
	block := blockTags[n.Data]
	switch bx.display {
	case "block":
		block = true
	case "inline":
		if n.Data != "li" && n.Data != "body" && n.Data != "html" {
			block = false
		}
	}
	if block {
		c.block(n, bc, st, bx, blockOpts{})
		return
	}
	if bx.bgSet {
		st.runBg = bx.bg
	}
	if bx.inlineBox {
		c.boxSpaceBefore(&bc)
	}
	bc.st = st
	c.maybeBookmark(n, false)
	// A shaded badge gets a no-break space on each side, standing in for
	// the room around its icon.
	pad := bx.badge && st.runBg != ""
	if quote {
		c.text("“", &bc)
	}
	if pad {
		c.text("\u00a0", &bc)
	}
	c.generated(n, &bc, css.Before)
	c.children(n, bc)
	c.generated(n, &bc, css.After)
	if pad {
		c.text("\u00a0", &bc)
	}
	if quote {
		c.text("”", &bc)
	}
	if n.Data == "a" {
		c.endBookmark(attr(n, "name"), &bc)
	}
	c.endBookmark(attr(n, "id"), &bc)
	if bx.inlineBox && c.para != nil {
		c.para.spaceAfterBox = true
	}
}

type blockOpts struct {
	style    string
	indent   int
	keepNext bool
	bookmark bool // always bookmark the id, even if nothing links to it
	pre      bool
}

// enterBlock updates the context for the inside of a block element.
func (c *conv) enterBlock(bc *bctx, st style, bx box) {
	bc.st = st
	bc.align, bc.line, bc.firstLine, bc.bidi = st.align, st.line, st.textIndent, st.rtl
	if bx.avoidInside {
		bc.keepLines = true
	}
	if bx.marginStart > 0 {
		bc.indent = min(bc.indent+bx.marginStart, c.opt.TextWidth*2/3)
	}
	if bx.marginEnd > 0 {
		// Keep at least an inch for the text.
		end := min(bx.marginEnd, max(0, bc.avail-bc.indent-1440))
		bc.indentRight += end
		bc.avail -= end
	}
	shaded := false
	if bx.bgSet && !(bx.bg == "FFFFFF" && bc.shade == "") {
		bc.shade = bx.bg
		shaded = bx.bg != ""
	}
	c.boxBorders(bc, &bx, shaded)
}

// maxBorderSpace is the largest distance between a paragraph border and its
// text that Word accepts, in points.
const maxBorderSpace = 31

// boxEdges returns the paragraph borders that draw a block box: its CSS
// borders, with padding as each border's distance from the text. Shading
// fills a paragraph up to its borders, so padding on a shaded side without
// a border becomes a hairline in the background colour, and the shading
// covers the padding as it does in a browser. drawn is false when the box
// draws nothing. Rounded corners and shadows cannot be drawn and are
// ignored.
func boxEdges(bx *box, shade string, shaded bool) (bs [4]model.Border, drawn bool) {
	for side := range bs {
		b := bx.border(side)
		pad := bx.pad[side]
		if b.Style == "" {
			if !shaded || pad <= 0 {
				continue
			}
			b = model.Border{Style: "single", Size: 2, Color: shade}
		}
		b.Space = min(int(math.Round(pad)), maxBorderSpace)
		bs[side] = b
		drawn = true
	}
	return bs, drawn
}

// borderInset is how far a paragraph border and its spacing reach into the
// box, in twips. Paragraph borders are drawn outside the indents, so the
// indents grow by this much to put the border where the box starts.
func borderInset(b model.Border) int {
	if b.Style == "" {
		return 0
	}
	return int(math.Round((float64(b.Size)/8 + float64(b.Space)) * 20))
}

// boxBorders gives the paragraphs inside a block box the box's borders and
// padding, and indents them so the borders land where the box starts.
func (c *conv) boxBorders(bc *bctx, bx *box, shaded bool) {
	bs, drawn := boxEdges(bx, bc.shade, shaded)
	if !drawn {
		return
	}
	// Keep at least an inch for the text, however deep boxes are nested.
	// Paragraph borders are physical and indents are not, so in a
	// right-to-left paragraph the right border is at the start.
	start, end := startSide(bc.bidi), endSide(bc.bidi)
	bc.indent = min(bc.indent+borderInset(bs[start]), c.opt.TextWidth*2/3, max(bc.indent, bc.avail-1440))
	right := min(borderInset(bs[end]), max(0, bc.avail-bc.indent-1440))
	bc.indentRight += right
	bc.avail -= right
	bc.border = &bs
}

// separateBoxes keeps a box from merging with the box before it. Word draws
// adjacent paragraphs with identical borders as one box, which would join two
// cards, or turn list items that each have a bottom rule into a list with one
// rule under the last item. A one-unit change of colour is invisible but
// makes the borders differ. It changes the box's shared borders, so all of
// its paragraphs stay alike.
func separateBoxes(prev model.Block, cur *[4]model.Border) {
	p, ok := prev.(*model.Paragraph)
	if !ok || p.Props.Borders == nil || p.Props.Borders == cur || *p.Props.Borders != *cur {
		return
	}
	for i := range cur {
		b := &cur[i]
		if b.Style == "" {
			continue
		}
		if b.Color == "" {
			b.Color = "000000" // the automatic colour on a white page
			continue
		}
		// Flip the lowest bit of the blue channel.
		n := len(b.Color) - 1
		v, err := strconv.ParseUint(b.Color[n:], 16, 8)
		if err != nil {
			continue
		}
		b.Color = b.Color[:n] + strings.ToUpper(strconv.FormatUint(v^1, 16))
	}
}

func (c *conv) block(n *html.Node, bc bctx, st style, bx box, o blockOpts) {
	c.flushPara()
	if c.spaceBefore || bx.spaceAbove(n.Data) {
		c.keepShadingApart(bc, bx)
	}
	c.spaceBefore = false
	if bx.breakBefore {
		c.pendingBreak = true
	}
	if bx.avoidBefore {
		c.keepWithNext()
	}
	c.startBlock(&bc, &bx)
	if !c.boxBlock(n, bc, st, bx, o) {
		c.enterBlock(&bc, st, bx)
		c.blockBody(n, bc, st, bx, o)
	}
	c.endBlock(&bc, &bx)
	if bx.breakAfter {
		c.pendingBreak = true
	}
	if bx.avoidAfter {
		c.keepWithNext()
	}
	// A last child's margin shows below its parent too, as margins collapse
	// through a parent without padding or a border.
	c.spaceBefore = c.spaceBefore || bx.spaceBelow(n.Data)
}

// keepWithNext keeps the last paragraph so far on the same page as the
// block that follows it. Word has no way to forbid a break before a
// paragraph, so break-before: avoid also lands here.
func (c *conv) keepWithNext() {
	if c.para != nil {
		c.para.props.KeepNext = true
		return
	}
	if n := len(*c.sink); n > 0 {
		if p, ok := (*c.sink)[n-1].(*model.Paragraph); ok {
			p.Props.KeepNext = true
		}
	}
}

// keepShadingApart puts a spacer between a shaded paragraph and a block that
// starts shading of its own, where a browser leaves space between them. Word
// shades the space after a paragraph whenever the next paragraph is shaded,
// in any colour, so two cards with a gap between them were drawn as one
// block. Below a paragraph followed by an unshaded one, Word leaves the
// space after unshaded, and the gap shows.
func (c *conv) keepShadingApart(bc bctx, bx box) {
	if !bx.bgSet || bx.bg == "" || bx.bg == bc.shade || len(*c.sink) == 0 {
		return
	}
	if p, ok := (*c.sink)[len(*c.sink)-1].(*model.Paragraph); !ok || p.Props.Shade == "" || p.Props.Spacer {
		return
	}
	*c.sink = append(*c.sink, &model.Paragraph{Props: model.ParaProps{Shade: bc.shade, Spacer: true}})
}

// blockBody converts the content of a block whose context is set up.
func (c *conv) blockBody(n *html.Node, bc bctx, st style, bx box, o blockOpts) {
	if o.style != "" {
		bc.paraStyle = o.style
	}
	if o.indent > 0 {
		bc.indent = min(bc.indent+o.indent, c.opt.TextWidth*2/3)
	}
	if o.keepNext {
		bc.keepNext = true
	}
	c.maybeBookmark(n, o.bookmark)

	pn := c.pendingNum
	if !c.numbered(n, &bc, &bx, nil) {
		c.generated(n, &bc, css.Before)
	}
	numbered := c.pendingNum != pn
	pn = c.pendingNum
	switch {
	case o.pre && st.ws == wsPre:
		c.preformatted(n, bc)
	case bx.layout != "":
		c.layoutChildren(n, bc, bx)
	default:
		c.children(n, bc)
	}
	c.generated(n, &bc, css.After)
	c.endBookmark(attr(n, "id"), &bc)
	c.flushPara()
	if numbered && c.pendingNum == pn {
		c.forcePendingNum(&bc)
	}
}

// maxBoxTables is how deeply boxes nest as tables. Deeper boxes are drawn
// with paragraph borders inside the innermost table.
const maxBoxTables = 5

// boxBlock draws a block box that has a border, or a background and
// padding. The content is converted first, as the inside of a table cell:
//
//   - A single paragraph keeps paragraph borders (w:pBdr), which every
//     reader draws whole around one paragraph: a heading's underline, a
//     one-line callout, a pill.
//   - Anything more becomes a one-cell table: the borders become cell
//     borders, the background cell shading and the padding cell margins.
//     Readers differ in how they join the borders of adjacent paragraphs
//     (Word for the web draws the sides of each paragraph apart), but all
//     draw a table cell as one box, with lists, tables and nested boxes
//     inside it.
//
// It returns false, having done nothing, when the box draws nothing or must
// use paragraph borders throughout: nested too deep, too narrow, or holding
// the marker of a list item, which a table cell cannot carry.
func (c *conv) boxBlock(n *html.Node, bc bctx, st style, bx box, o blockOpts) bool {
	if c.pendingNum != nil || bc.tables >= maxBoxTables {
		return false
	}
	shade, shaded := boxShade(&bc, &bx)
	edges, drawn := boxEdges(&bx, shade, shaded)
	if !drawn {
		return false
	}
	if !shaded && edges[model.Left].Style == "" && edges[model.Right].Style == "" {
		c.ruledBlock(n, bc, st, bx, o, edges)
		return true
	}

	// The box's place: the margin and the tag's own indent are outside it.
	indent := bc.indent
	if bx.marginStart > 0 {
		indent = min(indent+bx.marginStart, c.opt.TextWidth*2/3)
	}
	if o.indent > 0 {
		indent = min(indent+o.indent, c.opt.TextWidth*2/3)
	}
	width := bc.avail - indent - min(bx.marginEnd, max(0, bc.avail-indent-1440))
	explicit := false
	if bx.hasWidth {
		if w := c.resolveWidth(bx.width, &st, width); w > 0 && w < width {
			width, explicit = w, true
		}
	}
	var borders [4]model.Border
	var margins [4]int
	hasBorder := false
	inner := width
	for side := range borders {
		borders[side] = bx.border(side)
		margins[side] = int(math.Round(bx.pad[side] * 20))
		if borders[side].Style != "" {
			hasBorder = true
			inner -= borders[side].Size * 20 / 8
		}
		if side == model.Left || side == model.Right {
			inner -= margins[side]
		}
	}
	if inner < 1440 {
		return false
	}

	cb := bctx{
		st:        st,
		paraStyle: bc.paraStyle,
		align:     st.align,
		line:      st.line,
		firstLine: st.textIndent,
		bidi:      st.rtl,
		shade:     shade,
		link:      bc.link,
		listLevel: -1,
		avail:     inner,
		depth:     bc.depth,
		tables:    bc.tables + 1,
	}
	o.indent = 0
	var blocks []model.Block
	savedSink, pageBreak := c.sink, c.pendingBreak
	c.sink, c.pendingBreak = &blocks, false
	restore := c.newBlockList()
	c.blockBody(n, cb, st, bx, o)
	c.sink = savedSink
	restore()

	if len(blocks) == 0 {
		c.pendingBreak = c.pendingBreak || pageBreak
		return true
	}
	if p, ok := blocks[0].(*model.Paragraph); ok && len(blocks) == 1 && (p.Props.Num == nil || c.marks[p] != nil) {
		// Move the paragraph from the cell's frame to the page's.
		pp := &p.Props
		left := indent + borderInset(edges[startSide(st.rtl)])
		pp.IndentLeft += left
		pp.IndentRight += bc.indentRight + (bc.avail - indent - width) + borderInset(edges[endSide(st.rtl)])
		if len(pp.Tabs) > 0 {
			tabs := make([]model.TabStop, len(pp.Tabs))
			for i, t := range pp.Tabs {
				tabs[i] = model.TabStop{Pos: t.Pos + left, Align: t.Align}
			}
			pp.Tabs = tabs
		}
		pp.Borders = &edges
		pp.PageBreakBefore = pp.PageBreakBefore || pageBreak
		pp.KeepNext = pp.KeepNext || bc.keepNext
		// The paragraph is the box now: the box's margins are its own.
		delete(c.edges, p)
		c.appendBlock(p, bc.owner)
		return true
	}
	c.spaceBlocks(blocks)

	cell := model.Cell{Blocks: blocks, Width: width, Margins: &margins}
	if hasBorder {
		cell.Borders = &borders
	}
	if shaded {
		cell.Shade = shade
		// The cell is shaded; its paragraphs need not be.
		for _, b := range blocks {
			if p, ok := b.(*model.Paragraph); ok && p.Props.Shade == shade {
				p.Props.Shade = ""
			}
		}
	}
	t := &model.Table{
		Cols:       []int{width},
		Rows:       []model.Row{{Cells: []model.Cell{cell}}},
		Indent:     indent,
		Width:      width,
		Fixed:      true,
		BidiVisual: st.rtl,
	}
	if explicit && bx.autoLeft && bx.autoRight {
		t.Align = "center"
	}
	if pageBreak {
		// Word ignores a page break inside a table.
		c.appendBlock(&model.Paragraph{Props: model.ParaProps{PageBreakBefore: true}}, bc.owner)
	}
	c.appendBlock(t, bc.owner)
	return true
}

// boxShade returns the background a block box draws: the colour, and
// whether it is drawn at all. White is not drawn on the white page.
func boxShade(bc *bctx, bx *box) (shade string, shaded bool) {
	if bx.bgSet && !(bx.bg == "FFFFFF" && bc.shade == "") {
		return bx.bg, bx.bg != ""
	}
	return bc.shade, false
}

// ruledBlock draws a block whose only decoration is a rule above or below
// it, such as a section with a separator under it. That is not a box: the
// content is converted as usual, the top rule goes on its first paragraph
// and the bottom rule on its last. Where the content starts or ends with a
// table, an empty paragraph between it and the rule carries the rule.
func (c *conv) ruledBlock(n *html.Node, bc bctx, st style, bx box, o blockOpts, edges [4]model.Border) {
	plain := bx
	plain.bStyle = [4]string{}
	c.enterBlock(&bc, st, plain)
	var blocks []model.Block
	saved := c.sink
	c.sink = &blocks
	c.blockBody(n, bc, st, bx, o)
	c.sink = saved
	if len(blocks) == 0 {
		return
	}
	rule := func(i, side int) bool {
		p, ok := blocks[i].(*model.Paragraph)
		if !ok {
			return false
		}
		var b [4]model.Border
		if p.Props.Borders != nil {
			b = *p.Props.Borders // shared with the rest of a nested box
		}
		if b[side].Style == "" {
			b[side] = edges[side]
			p.Props.Borders = &b
		}
		return true
	}
	// ruleAlone is an empty paragraph drawing rule e on the given side.
	ruleAlone := func(e model.Border, side int) model.Block {
		e.Space = 0
		var b [4]model.Border
		b[side] = e
		return &model.Paragraph{Props: model.ParaProps{IndentLeft: bc.indent, IndentRight: bc.indentRight, Borders: &b}}
	}
	// The empty paragraph stands in for the padding: it sits between the
	// table and the rule, so the rule does not merge with a table border.
	if edges[model.Top].Style != "" && !rule(0, model.Top) {
		blocks = append([]model.Block{ruleAlone(edges[model.Top], model.Top)}, blocks...)
	}
	if edges[model.Bottom].Style != "" && !rule(len(blocks)-1, model.Bottom) {
		blocks = append(blocks, ruleAlone(edges[model.Bottom], model.Bottom))
	}
	for _, b := range blocks {
		c.appendBlock(b, bc.owner)
	}
}

// appendBlock adds a finished block, made by the element numbered owner, to
// the current sink.
func (c *conv) appendBlock(b model.Block, owner int) {
	if p, ok := b.(*model.Paragraph); ok && p.Props.Borders != nil && len(*c.sink) > 0 {
		separateBoxes((*c.sink)[len(*c.sink)-1], p.Props.Borders)
	}
	*c.sink = append(*c.sink, b)
	c.place(b, owner)
}

// preformatted handles the body of a <pre>. The parser has already dropped
// the newline right after the start tag; a final newline before the end tag
// is dropped here so the block does not end with an empty line.
func (c *conv) preformatted(n *html.Node, bc bctx) {
	c.children(n, bc)
	p := c.para
	if p == nil {
		return
	}
	for i := len(p.items) - 1; i >= 0; i-- {
		it := &p.items[i]
		if it.isBookmark() {
			continue
		}
		if n := len(it.text); it.kind == itemText && n > 0 && it.text[n-1] == '\n' {
			it.text = it.text[:n-1]
			if len(it.text) == 0 {
				p.items = append(p.items[:i], p.items[i+1:]...)
				p.force = true
			}
		}
		break
	}
}

func (c *conv) foreign(n *html.Node, bc bctx) {
	switch n.Data {
	case "svg":
		c.inlineSVG(n, bc)
	case "math":
		c.warn("math", "MathML is not supported; only its text was kept")
		c.text(strings.Join(strings.Fields(textContent(n)), " "), &bc)
	}
}

// ---- paragraphs ----

func (c *conv) ensurePara(bc *bctx) {
	if c.para != nil {
		return
	}
	p := &paraBuilder{lastSpace: true, owner: bc.owner, font: bc.st.font}
	if bc.st.sizeSet {
		p.halfPt = int(math.Round(bc.st.emPt * 2))
	}
	font := bc.st.font
	if font == "" && bc.paraStyle == model.StyleSourceCode {
		font = model.MonoFont
	}
	if font == "" {
		font = c.doc.Defaults.Font
	}
	if font == "" {
		font = model.BodyFont
	}
	p.props = model.ParaProps{
		Style:       bc.paraStyle,
		Align:       bc.align,
		IndentLeft:  bc.indent,
		IndentRight: bc.indentRight,
		FirstLine:   bc.firstLine,
		Line:        wordLine(bc.line, font),
		Shade:       bc.shade,
		Borders:     bc.border,
		Tabs:        bc.tabs,
		KeepNext:    bc.keepNext,
		KeepLines:   bc.keepLines,
		Bidi:        bc.bidi,
	}
	if p.props.Align == "left" && !bc.bidi {
		p.props.Align = "" // every built-in style is already left aligned
	}
	if c.pendingBreak {
		p.props.PageBreakBefore = true
		c.pendingBreak = false
	}
	if pn := c.pendingNum; pn != nil {
		switch {
		case pn.mark != nil:
			p.mark, p.force = pn.mark, true
			p.props.Num = &model.NumRef{Indented: true}
			pn.mark.place(&p.props)
		case pn.implied && p.props.IndentLeft == pn.left:
			p.props.Num = &model.NumRef{ID: pn.id, Level: pn.level}
			p.props.IndentLeft, p.props.FirstLine = 0, 0
		default:
			p.props.Num = &model.NumRef{ID: pn.id, Level: pn.level, Indented: true}
			p.props.FirstLine = pn.at - p.props.IndentLeft
		}
		c.pendingNum = nil
	}
	for _, name := range c.pendingBookmarks {
		p.bookmark(name)
	}
	c.pendingBookmarks = c.pendingBookmarks[:0]
	if c.carry != nil {
		p.items = append(p.items, c.carry...)
		c.carry = nil
	}
	c.para = p
}

func (c *conv) runProps(bc *bctx) model.RunProps {
	st := &bc.st
	rp := model.RunProps{
		Font:      st.font,
		Bold:      st.bold,
		Italic:    st.italic,
		Underline: st.underline,
		Strike:    st.strike,

		UnderlineStyle: st.underlineStyle,
		UnderlineColor: st.underlineColor,
		DoubleStrike:   st.doubleStrike,

		SmallCaps: st.smallCaps,
		Caps:      st.caps,
		Color:     st.color,
		Shade:     st.runBg,
		Vert:      st.vert,
		RTL:       st.rtl,
		Spacing:   int(math.Round(st.letterSpacing * 20)),
	}
	if rp.Color != "" {
		rp.Color = c.readableColor(rp.Color, st.backdrop)
	}
	if st.sizeSet {
		rp.SizeHalfPt = int(math.Round(st.emPt * 2))
	}
	if st.code && bc.paraStyle != model.StyleSourceCode {
		rp.Style = model.StyleVerbatimChar
	}
	if st.lang != c.doc.Meta.Lang {
		rp.Lang = st.lang
	}
	return rp
}

func isCollapsible(b byte) bool {
	return b == ' ' || b == '\n' || b == '\t' || b == '\r' || b == '\f'
}

// text adds a text node's content to the current paragraph, applying the
// white-space rules in effect.
func (c *conv) text(s string, bc *bctx) {
	if s == "" {
		return
	}
	if bc.st.lower {
		s = strings.ToLower(s)
	}
	if bc.st.ws == wsPre {
		if strings.IndexByte(s, '\r') >= 0 {
			s = strings.ReplaceAll(strings.ReplaceAll(s, "\r\n", "\n"), "\r", "\n")
		}
		c.ensurePara(bc)
		c.addText(s, bc, true)
		c.para.lastSpace = false
		return
	}

	if c.para != nil && c.para.spaceAfterBox {
		// White space in s separates the box by itself; only a word that
		// would touch the box needs a space.
		c.para.spaceAfterBox = false
		if r, ok := firstVisibleRune(s); ok && !c.para.lastSpace && (unicode.IsLetter(r) || unicode.IsDigit(r)) {
			c.addText(" ", bc, false)
			c.para.lastSpace = true
		}
	}
	keepNL := bc.st.ws == wsPreLine
	last := c.para == nil || c.para.lastSpace
	buf := make([]byte, 0, len(s))
	for i := 0; i < len(s); i++ {
		b := s[i]
		if !isCollapsible(b) {
			buf = append(buf, b)
			last = false
			continue
		}
		if keepNL && b == '\n' {
			if n := len(buf); n > 0 && buf[n-1] == ' ' {
				buf = buf[:n-1]
			}
			buf = append(buf, '\n')
			last = true
			continue
		}
		if !last {
			buf = append(buf, ' ')
			last = true
		}
	}
	if len(buf) == 0 {
		return
	}
	c.ensurePara(bc)
	c.addText(string(buf), bc, false)
	c.para.lastSpace = last
}

func (c *conv) addText(s string, bc *bctx, pre bool) {
	p := c.para
	rp := c.runProps(bc)
	if n := len(p.items); n > 0 {
		last := &p.items[n-1]
		if last.kind == itemText && last.pre == pre && last.link == bc.link && last.rp == rp {
			// Appending to a byte slice keeps a paragraph built from many
			// small text nodes linear; string concatenation would not be.
			last.text = append(last.text, s...)
			return
		}
	}
	p.items = append(p.items, item{kind: itemText, text: []byte(s), pre: pre, rp: rp, link: bc.link})
}

// trimTrailing removes collapsible space from the end of the paragraph.
func (p *paraBuilder) trimTrailing() {
	for i := len(p.items) - 1; i >= 0; i-- {
		it := &p.items[i]
		if it.isBookmark() {
			continue
		}
		if it.kind != itemText || it.pre {
			return
		}
		it.text = bytes.TrimRight(it.text, " ")
		if len(it.text) != 0 {
			return
		}
		p.items = append(p.items[:i], p.items[i+1:]...)
	}
}

func (c *conv) lineBreak(bc *bctx) {
	c.ensurePara(bc)
	c.para.trimTrailing()
	c.para.items = append(c.para.items, item{kind: itemBreak, link: bc.link})
	c.para.lastSpace = true
}

func (c *conv) flushPara() {
	p := c.para
	if p == nil {
		return
	}
	c.para = nil
	p.trimTrailing()
	// A line break at the very end of a block adds no line in a browser,
	// unless it is all the block contains.
	for i := len(p.items) - 1; i >= 0; i-- {
		if p.items[i].isBookmark() {
			continue
		}
		if p.items[i].kind == itemBreak {
			p.items = append(p.items[:i], p.items[i+1:]...)
			p.force = true
			p.trimTrailing()
		}
		break
	}

	para := &model.Paragraph{Props: p.props}
	var cur *model.Link
	var curRef *linkRef
	content := false
	ended := map[string]bool{}
	for i := range p.items {
		if p.items[i].kind == itemBookmarkEnd {
			ended[string(p.items[i].text)] = true
		}
	}
	for i := range p.items {
		it := &p.items[i]
		var in model.Inline
		switch it.kind {
		case itemText:
			in = &model.Text{Text: string(it.text), Props: it.rp}
			content = true
		case itemBreak:
			in = &model.LineBreak{}
			content = true
		case itemTab:
			in = &model.Text{Text: "\t", Props: it.rp}
			content = true
		case itemImage:
			in = it.img
			content = true
		case itemBookmark:
			in = &model.Bookmark{Name: string(it.text), Open: ended[string(it.text)]}
		case itemBookmarkEnd:
			in = &model.BookmarkEnd{Name: string(it.text)}
		case itemNoteRef:
			in = &model.FootnoteRef{ID: it.note}
			content = true
		case itemField:
			in = &model.Field{Code: it.field, Text: string(it.text), Props: it.rp}
			content = true
		}
		if it.kind == itemBookmarkEnd && it.link == nil {
			// The element that ends here is around the link before it.
			cur, curRef = nil, nil
		}
		if !it.isBookmark() && it.link != curRef {
			cur, curRef = nil, it.link
			if it.link != nil {
				cur = &model.Link{URL: it.link.url, Anchor: it.link.anchor, Tooltip: it.link.tooltip}
				para.Inlines = append(para.Inlines, cur)
			}
		}
		if cur != nil {
			cur.Inlines = append(cur.Inlines, in)
		} else {
			para.Inlines = append(para.Inlines, in)
		}
	}
	if !content && !p.force {
		// Nothing to show: hand what the paragraph was carrying to the next.
		for i := range p.items {
			if p.items[i].kind == itemBookmark {
				c.pendingBookmarks = append(c.pendingBookmarks, string(p.items[i].text))
			}
		}
		if p.props.PageBreakBefore {
			c.pendingBreak = true
		}
		return
	}
	if !content {
		para.Props.MarkFont, para.Props.MarkHalfPt = p.font, p.halfPt
	}
	if p.mark != nil {
		c.marks[para] = p.mark
	}
	c.appendBlock(para, p.owner)
}

// forcePendingNum writes an empty list item when the item's marker has not
// been used by any paragraph: an empty <li>, or one that starts with a
// nested list or a table.
func (c *conv) forcePendingNum(bc *bctx) {
	if c.pendingNum == nil {
		return
	}
	c.ensurePara(bc)
	c.para.force = true
	c.flushPara()
}

// ---- bookmarks and links ----

// bookmarkName maps an HTML id to a name Word accepts: at most 40
// characters, starting with a letter, with letters, digits and underscores
// only, and unique without regard to case.
func (c *conv) bookmarkName(id string) string {
	if name, ok := c.bookmarks[id]; ok {
		return name
	}
	b := make([]byte, 0, len(id))
	for i := 0; i < len(id) && len(b) < 32; i++ {
		ch := id[i]
		if (ch >= 'a' && ch <= 'z') || (ch >= 'A' && ch <= 'Z') || (ch >= '0' && ch <= '9') || ch == '_' {
			b = append(b, ch)
		} else {
			b = append(b, '_')
		}
	}
	name := string(b)
	if name == "" || !((name[0] >= 'a' && name[0] <= 'z') || (name[0] >= 'A' && name[0] <= 'Z')) {
		name = "b_" + name
	}
	if name != id || c.usedNames[strings.ToLower(name)] {
		base := name
		for {
			c.nameSeq[base]++
			name = base + "_" + strconv.Itoa(c.nameSeq[base])
			if !c.usedNames[strings.ToLower(name)] {
				break
			}
		}
	}
	c.usedNames[strings.ToLower(name)] = true
	c.bookmarks[id] = name
	return name
}

func (c *conv) bookmark(id string) {
	if c.bookmarked[id] {
		return
	}
	c.bookmarked[id] = true
	name := c.bookmarkName(id)
	if c.para != nil {
		c.para.bookmark(name)
	} else {
		c.pendingBookmarks = append(c.pendingBookmarks, name)
	}
}

func (it *item) isBookmark() bool { return it.kind == itemBookmark || it.kind == itemBookmarkEnd }

// bookmark begins a bookmark here, which is empty unless endBookmark follows.
func (p *paraBuilder) bookmark(name string) {
	if p.bookmarks == nil {
		p.bookmarks = map[string]bool{}
	}
	p.bookmarks[name] = true
	p.items = append(p.items, item{kind: itemBookmark, text: []byte(name)})
}

// endBookmark puts the end of the bookmark for an id after the text of its
// element. A bookmark that began in another paragraph stays empty.
func (c *conv) endBookmark(id string, bc *bctx) {
	if id == "" || !c.bookmarked[id] || c.para == nil {
		return
	}
	name := c.bookmarkName(id)
	if c.para.bookmarks[name] {
		c.para.items = append(c.para.items, item{kind: itemBookmarkEnd, text: []byte(name), link: bc.link})
	}
	delete(c.para.bookmarks, name)
}

// maybeBookmark bookmarks the element's id if something links to it, or
// unconditionally when always is set.
func (c *conv) maybeBookmark(n *html.Node, always bool) {
	if id := attr(n, "id"); id != "" && (always || c.refs[id]) {
		c.bookmark(id)
	}
}

func (c *conv) linkTarget(n *html.Node) *linkRef {
	href := strings.TrimSpace(attr(n, "href"))
	if href == "" {
		return nil
	}
	if href[0] == '#' {
		frag := fragmentID(href)
		if frag == "" || !c.ids[frag] {
			return nil
		}
		return &linkRef{anchor: c.bookmarkName(frag)}
	}
	u, err := url.Parse(href)
	if err != nil {
		c.warn("link", "dropped a link with an invalid URL: "+shorten(href))
		return nil
	}
	if c.base != nil {
		u = c.base.ResolveReference(u)
	}
	switch strings.ToLower(u.Scheme) {
	case "", "http", "https", "mailto", "tel", "sms", "ftp", "ftps", "file":
	default:
		return nil // javascript:, data: and the like
	}
	return &linkRef{url: u.String(), tooltip: strings.TrimSpace(attr(n, "title"))}
}

// isTOCMarker reports whether an element marks where the table of contents
// goes: any element with the ARIA role doc-toc, which is how generators such
// as pandoc mark the contents they write themselves.
func isTOCMarker(n *html.Node) bool {
	for _, r := range strings.Fields(strings.ToLower(attr(n, "role"))) {
		if r == "doc-toc" {
			return true
		}
	}
	return false
}
