package dom

import (
	"math"
	"slices"
	"strings"

	"golang.org/x/net/html"

	"github.com/gomcpgo/htmltodocx/internal/css"
	"github.com/gomcpgo/htmltodocx/internal/model"
)

// Page sizes named by the CSS Paged Media specification, in portrait, in
// millimetres or inches as they are defined.
var pageSizes = map[string][2]float64{ // width, height in points
	"a5":     {mmPt(148), mmPt(210)},
	"a4":     {mmPt(210), mmPt(297)},
	"a3":     {mmPt(297), mmPt(420)},
	"b5":     {mmPt(176), mmPt(250)},
	"b4":     {mmPt(250), mmPt(353)},
	"jis-b5": {mmPt(182), mmPt(257)},
	"jis-b4": {mmPt(257), mmPt(364)},
	"letter": {8.5 * 72, 11 * 72},
	"legal":  {8.5 * 72, 14 * 72},
	"ledger": {11 * 72, 17 * 72},
}

func mmPt(mm float64) float64 { return mm * 72 / 25.4 }

// Bounds of a page side, in twips: one inch, and the 22 inches Word allows.
const (
	minPageSide = 1440
	maxPageSide = 31680
)

// pageCSS reads the document's @page rules for all pages.
func (c *conv) pageCSS() model.PageCSS {
	if c.sheet == nil {
		return c.readPage(nil)
	}
	if c.sheet.PageRulesSkipped() > 0 {
		c.warn("page", "@page rules for some pages only (:first, :left or :right) were ignored")
	}
	return c.readPage(c.sheet.PageDecls())
}

// readPage reads the declarations of @page rules: size, margins and the
// distances of the header and footer. Only lengths in absolute units are
// taken, since a page has no font size or containing block for em or % to
// refer to. What is dropped is reported.
func (c *conv) readPage(decls []css.Decl) model.PageCSS {
	p := model.PageCSS{Margins: [4]int{-1, -1, -1, -1}, Header: -1, Footer: -1}
	for _, d := range decls {
		val := strings.ToLower(strings.TrimSpace(d.Value))
		switch d.Prop {
		case "size":
			if !c.pageSize(&p, val) {
				c.warn("page", "@page size "+shorten(d.Value)+" was ignored")
			}
		case "margin":
			v, ok := expand4(css.Fields(val))
			if !ok {
				c.warn("page", "@page margin "+shorten(d.Value)+" was ignored")
				continue
			}
			for side, s := range v {
				c.pageMargin(&p, side, s)
			}
		case "margin-top":
			c.pageMargin(&p, model.Top, val)
		case "margin-right":
			c.pageMargin(&p, model.Right, val)
		case "margin-bottom":
			c.pageMargin(&p, model.Bottom, val)
		case "margin-left":
			c.pageMargin(&p, model.Left, val)
		case "--header-distance":
			p.Header = c.pageDistance(val)
		case "--footer-distance":
			p.Footer = c.pageDistance(val)
		}
	}
	return p
}

// pageDistance reads the distance of a header or footer from the edge of
// the paper, or returns -1.
func (c *conv) pageDistance(val string) int {
	pt, ok := absolutePoints(val)
	if !ok || pt < 0 {
		c.warn("page", "@page distance "+shorten(val)+" was ignored")
		return -1
	}
	return clampTwips(pt, 0, maxPageSide)
}

// pageSize applies a size declaration: "auto", an orientation, a named size
// with or without an orientation, or one or two lengths.
func (c *conv) pageSize(p *model.PageCSS, val string) bool {
	f := css.Fields(val)
	if len(f) == 0 || len(f) > 2 {
		return false
	}
	if len(f) == 1 && f[0] == "auto" {
		p.Width, p.Height, p.Orientation = 0, 0, ""
		return true
	}
	var w, h float64
	orient := ""
	var lengths []float64
	for _, t := range f {
		switch {
		case t == "portrait" || t == "landscape":
			if orient != "" {
				return false
			}
			orient = t
		case pageSizes[t] != [2]float64{}:
			if w != 0 || len(lengths) > 0 {
				return false
			}
			w, h = pageSizes[t][0], pageSizes[t][1]
		default:
			pt, ok := absolutePoints(t)
			if !ok || pt <= 0 || w != 0 || orient != "" {
				return false
			}
			lengths = append(lengths, pt)
		}
	}
	switch len(lengths) {
	case 1:
		w, h = lengths[0], lengths[0]
	case 2:
		w, h = lengths[0], lengths[1]
	}
	if w > 0 {
		// A named size with landscape turns the page; two lengths say
		// exactly which way round it is.
		if orient == "landscape" && w < h || orient == "portrait" && w > h {
			w, h = h, w
		}
		p.Width = clampTwips(w, minPageSide, maxPageSide)
		p.Height = clampTwips(h, minPageSide, maxPageSide)
		if orient == "" && len(lengths) == 2 && w > h {
			orient = "landscape"
		}
	}
	p.Orientation = orient
	return true
}

func (c *conv) pageMargin(p *model.PageCSS, side int, val string) {
	if val == "auto" {
		return
	}
	pt, ok := absolutePoints(val)
	if !ok || pt < 0 {
		c.warn("page", "@page margin "+shorten(val)+" was ignored")
		return
	}
	p.Margins[side] = clampTwips(pt, 0, maxPageSide)
}

// absolutePoints converts a length in an absolute unit (px, pt, pc, in, cm,
// mm, Q) or a bare 0 to points.
func absolutePoints(s string) (float64, bool) {
	l, ok := css.ParseLength(s)
	if !ok {
		return 0, false
	}
	switch l.Unit {
	case "em", "rem", "ex", "ch", "%":
		return 0, false
	}
	return l.Points(0, 0)
}

// clampTwips converts points to twips within [lo, hi]. It clamps before
// converting, since converting a huge float to int is undefined.
func clampTwips(pt float64, lo, hi int) int {
	tw := math.Round(pt * 20)
	if !(tw >= float64(lo)) { // also catches NaN
		return lo
	}
	if tw > float64(hi) {
		return hi
	}
	return int(tw)
}

// followPage starts a section where the page an element is on changes, as a
// browser starts a page there. Word can start one only between blocks of the
// body, so a change inside a table, a list, a box, a note or a header is
// reported and ignored.
func (c *conv) followPage(n *html.Node, bc *bctx, name string) {
	if c.inNote || c.sink != &c.doc.Blocks || bc.tables > 0 || bc.listLevel >= 0 {
		if name != "" && name != bc.page {
			c.warn("page", "a named page inside a table, a list or a box was ignored")
		}
		return
	}
	if name != "" {
		bc.page = name
	}
	if bc.page == c.section.Page {
		return
	}
	c.flushCarry(bc)
	c.flushPara()
	if len(c.doc.Blocks) > c.sectionFrom {
		// The section before ends with the last paragraph, or with one
		// added for it after a table.
		last, ok := c.doc.Blocks[len(c.doc.Blocks)-1].(*model.Paragraph)
		if !ok {
			last = &model.Paragraph{Props: model.ParaProps{Spacer: true}}
			c.doc.Blocks = append(c.doc.Blocks, last)
		}
		last.Props.Section = c.section
		c.section = &model.Section{}
		c.doc.Sections = append(c.doc.Sections, c.section)
		c.sectionFrom = len(c.doc.Blocks)
	}
	c.section.Page = bc.page
	c.sectionBy = n
	w, h := c.pageArea(bc.page)
	bc.avail += w - c.opt.TextWidth
	c.opt.TextWidth, c.opt.TextHeight = w, h
}

// pageArea returns the text area of the pages of a name, "" for the plain
// ones.
func (c *conv) pageArea(name string) (width, height int) {
	if name == "" {
		return c.plainArea[0], c.plainArea[1]
	}
	if a, ok := c.pageAreas[name]; ok {
		return a[0], a[1]
	}
	width, height = c.plainArea[0], c.plainArea[1]
	if c.opt.NamedPage != nil {
		var decls []css.Decl
		if c.sheet != nil {
			decls = c.sheet.NamedPageDecls(name)
		}
		width, height = c.opt.NamedPage(name, c.readPage(decls))
	}
	c.pageAreas[name] = [2]int{width, height}
	return width, height
}

// pageHeader converts a hidden header or footer that stands in the body or
// in the element that started a section. It belongs to the section, and to
// the pages that data-page names: "first", "even", or all others.
func (c *conv) pageHeader(n *html.Node, bc bctx) {
	if c.inNote || n.Parent == nil || n.Parent.Data != "body" && n.Parent != c.sectionBy {
		return
	}
	h := &model.Header{Footer: n.Data == "footer", Type: "default"}
	switch p := attr(n, "data-page"); p {
	case "first", "even":
		h.Type = p
	}
	h.Blocks = c.noteBlocks(n, bc, "")
	c.headerSrc[h] = headerSource{n, c.opt.TextWidth}
	for i, o := range c.section.Headers {
		if o.Footer == h.Footer && o.Type == h.Type {
			c.section.Headers[i] = h
			return
		}
	}
	c.section.Headers = append(c.section.Headers, h)
}

// fieldCodes are the fields that a span with data-field stands for.
var fieldCodes = map[string]string{"page": "PAGE", "pages": "NUMPAGES"}

// field adds a field that Word fills in, with the text of the span as what
// it shows until then.
func (c *conv) field(code string, n *html.Node, bc bctx, st style) {
	bc.st = st
	c.ensurePara(&bc)
	text := strings.Join(strings.Fields(textContent(n)), " ")
	c.para.items = append(c.para.items, item{kind: itemField, field: code, text: []byte(text), rp: c.runProps(&bc), link: bc.link})
	c.para.lastSpace = false
}

// sectionHeaders gives the headers or footers of the document to a section
// without its own, where Word would show others: it shows those of the
// section before, and as wide as they were made. Those of the document are
// the first section's, apart from the one for its first page, and are made
// again for a section whose text has another width.
func (c *conv) sectionHeaders() {
	of := func(hs []*model.Header, footer, first bool) []*model.Header {
		var out []*model.Header
		for _, h := range hs {
			if h.Footer == footer && (first || h.Type != "first") {
				out = append(out, h)
			}
		}
		return out
	}
	for _, footer := range []bool{false, true} {
		doc := of(c.doc.Sections[0].Headers, footer, false)
		shown := doc
		for _, s := range c.doc.Sections[1:] {
			if own := of(s.Headers, footer, true); len(own) > 0 {
				shown = of(own, footer, false)
				continue
			}
			var want []*model.Header
			def := false
			for _, h := range doc {
				want = append(want, c.headerFor(h, s.Page))
				def = def || h.Type == "default"
			}
			if !def && len(shown) > 0 {
				want = append(want, &model.Header{Footer: footer, Type: "default"})
			}
			if slices.Equal(shown, want) {
				continue
			}
			s.Headers = append(s.Headers, want...)
			shown = want
		}
	}
}

// headerFor returns a header or footer as it is on the pages of a name: the
// same, or made again where their text has another width.
func (c *conv) headerFor(h *model.Header, page string) *model.Header {
	src := c.headerSrc[h]
	width, height := c.pageArea(page)
	if src.n == nil || src.width == width {
		return h
	}
	key := headerKey{h, width}
	if again, ok := c.headerAgain[key]; ok {
		return again
	}
	saved, savedH := c.opt.TextWidth, c.opt.TextHeight
	c.opt.TextWidth, c.opt.TextHeight = width, height
	again := &model.Header{Footer: h.Footer, Type: h.Type, Blocks: c.noteBlocks(src.n, bctx{}, "")}
	c.opt.TextWidth, c.opt.TextHeight = saved, savedH
	c.headerAgain[key] = again
	return again
}

// headerSource is the element a header or footer was made from, and the
// width of the text it was made for.
type headerSource struct {
	n     *html.Node
	width int
}

type headerKey struct {
	h     *model.Header
	width int
}
