package ooxml

import (
	"strconv"
	"strings"

	"github.com/gomcpgo/htmltodocx/internal/model"
)

type relationship struct {
	id       string
	typ      string
	target   string
	external bool
}

type media struct {
	data *model.ImageData
	name string // file name under word/media
}

// pkgState is what the parts of a package share: media files, and the
// counters for ids that must be unique across the whole document.
type pkgState struct {
	media     []*media
	mediaByID map[*model.ImageData]*media
	bookmarks int
	// openBookmarks holds the ids of bookmarks whose end is still to come.
	openBookmarks map[string]int
	drawings      int

	tocEntries map[*model.Paragraph]*tocEntry // headings listed in a table of contents
	tocOrder   []*tocEntry

	// With a reference document: the ids our styles are written with, and
	// what is added to our list ids to keep them apart from its own.
	styleMap  map[string]string
	numOffset int
	// The setup of the plain pages and of the named ones, the references
	// to the headers and footers of each section, and those of a reference
	// document, which go in the first section (sectExtra, titlePg).
	page         Page
	named        map[string]Page
	headerRefs   map[*model.Section]string
	firstSection *model.Section
	sectExtra    string
	titlePg      bool
	reference    bool // the styles are those of a reference document
}

func newPkgState() *pkgState {
	return &pkgState{mediaByID: map[*model.ImageData]*media{}, openBookmarks: map[string]int{}}
}

// docWriter builds one part, such as word/document.xml, and collects the
// relationships it needs.
type docWriter struct {
	*pkgState
	b         buf
	rels      []relationship
	linkIDs   map[string]string
	mediaRIDs map[*media]string
	// noteMark puts a footnote's mark at the start of the next paragraph.
	noteMark bool
}

func newDocWriter(st *pkgState) *docWriter {
	return &docWriter{pkgState: st, linkIDs: map[string]string{}, mediaRIDs: map[*media]string{}}
}

func (d *docWriter) addRel(typ, target string, external bool) string {
	id := "rId" + strconv.Itoa(len(d.rels)+1)
	d.rels = append(d.rels, relationship{id, typ, target, external})
	return id
}

func (d *docWriter) document(doc *model.Document) {
	b := &d.b
	b.s(xmlHeader, `<w:document xmlns:w="`, nsW, `" xmlns:r="`, nsR, `" xmlns:wp="`, nsWP,
		`" xmlns:a="`, nsA, `" xmlns:pic="`, nsPic, `"><w:body>`)
	d.tocEntries, d.tocOrder = planTOC(doc)
	d.blocks(doc.Blocks, false)
	d.sectPr(doc.Sections[len(doc.Sections)-1])
	b.s(`</w:body></w:document>`)
}

func (d *docWriter) blocks(blocks []model.Block, inCell bool) {
	prevTable := false
	for _, blk := range blocks {
		switch v := blk.(type) {
		case *model.Paragraph:
			d.paragraph(v, prevTable)
			prevTable = false
		case *model.HorizontalRule:
			d.b.s(`<w:p><w:pPr><w:pBdr><w:bottom w:val="single" w:sz="6" w:space="1" w:color="A6A6A6"/></w:pBdr>`)
			if v.IndentLeft > 0 {
				d.b.s(`<w:ind w:left="`)
				d.b.i(v.IndentLeft)
				d.b.s(`"/>`)
			}
			d.b.s(`</w:pPr></w:p>`)
			prevTable = false
		case *model.Table:
			if prevTable {
				// Word joins tables that touch; keep them apart.
				d.b.s(`<w:p/>`)
			}
			d.table(v)
			prevTable = true
		case *model.TOC:
			d.toc(v)
			prevTable = false
		}
	}
	// A cell must contain a paragraph, and must end with one. After a
	// table the paragraph is only there for that rule, so it is kept to a
	// point high instead of adding a blank line to the cell.
	switch {
	case inCell && len(blocks) == 0:
		d.b.s(`<w:p/>`)
	case inCell && prevTable:
		d.b.s(`<w:p><w:pPr><w:spacing w:before="0" w:after="0" w:line="20" w:lineRule="exact"/>`,
			`<w:rPr><w:sz w:val="2"/><w:szCs w:val="2"/></w:rPr></w:pPr></w:p>`)
	}
}

// spaceAfterTable is the space before a paragraph that follows a table: the
// same as the space after a paragraph, so a table is set off from the text
// below it as well as from the text above. Word puts no space after a table.
const spaceAfterTable = 160

func (d *docWriter) paragraph(p *model.Paragraph, afterTable bool) {
	b := &d.b
	pp := &p.Props
	if pp.Spacer {
		b.s(`<w:p><w:pPr>`)
		if pp.Shade != "" {
			b.s(`<w:shd w:val="clear" w:color="auto" w:fill="`, pp.Shade, `"/>`)
		}
		b.s(`<w:spacing w:before="0" w:after="0" w:line="20" w:lineRule="exact"/>`,
			`<w:rPr><w:sz w:val="2"/><w:szCs w:val="2"/></w:rPr>`)
		if pp.Section != nil {
			d.sectPr(pp.Section)
		}
		b.s(`</w:pPr></w:p>`)
		return
	}
	b.s(`<w:p>`)
	// Headings keep the larger space before that their style gives them, and
	// an empty paragraph (such as one carrying a section's rule) is already
	// a line of space. Spacing from CSS replaces this.
	before, hasBefore := spaceAfterTable, afterTable && len(p.Inlines) > 0 && !strings.HasPrefix(pp.Style, model.StyleHeadingPrefix)
	if pp.SpaceBeforeSet {
		before, hasBefore = pp.SpaceBefore, true
	}
	mark := b.Len()
	b.s(`<w:pPr>`)
	empty := b.Len()
	if pp.Style != "" {
		b.s(`<w:pStyle w:val="`)
		b.esc(d.sid(pp.Style))
		b.s(`"/>`)
	}
	if pp.KeepNext {
		b.s(`<w:keepNext/>`)
	}
	if pp.KeepLines {
		b.s(`<w:keepLines/>`)
	}
	if pp.PageBreakBefore {
		b.s(`<w:pageBreakBefore/>`)
	}
	indented := false
	if num := pp.Num; num != nil {
		indented = num.Indented
		switch {
		case num.ID == 0:
			// The style of a reference document has numbers of its own.
			if !d.reference {
				b.numPr(0, 0)
			}
		case !num.Style || d.reference:
			b.numPr(num.ID+d.numOffset, num.Level)
		}
	}
	b.borders("pBdr", pp.Borders)
	if pp.Shade != "" {
		b.s(`<w:shd w:val="clear" w:color="auto" w:fill="`, pp.Shade, `"/>`)
	}
	if len(pp.Tabs) > 0 {
		b.s(`<w:tabs>`)
		for _, t := range pp.Tabs {
			b.s(`<w:tab w:val="`, t.Align, `" w:pos="`)
			b.i(t.Pos)
			b.s(`"/>`)
		}
		b.s(`</w:tabs>`)
	}
	if pp.Bidi {
		b.s(`<w:bidi/>`)
	}
	if pp.Line > 0 || hasBefore || pp.SpaceAfterSet {
		b.s(`<w:spacing`)
		if hasBefore {
			b.s(` w:before="`)
			b.i(before)
			b.s(`"`)
		}
		if pp.SpaceAfterSet {
			b.s(` w:after="`)
			b.i(pp.SpaceAfter)
			b.s(`"`)
		}
		if pp.Line > 0 {
			b.s(` w:line="`)
			b.i(pp.Line)
			b.s(`" w:lineRule="auto"`)
		}
		b.s(`/>`)
	}
	if pp.IndentLeft > 0 || pp.IndentRight > 0 || pp.FirstLine != 0 || indented {
		b.s(`<w:ind`)
		if pp.IndentLeft > 0 || indented {
			b.s(` w:left="`)
			b.i(pp.IndentLeft)
			b.s(`"`)
		}
		if pp.IndentRight > 0 {
			b.s(` w:right="`)
			b.i(pp.IndentRight)
			b.s(`"`)
		}
		if pp.FirstLine > 0 || indented && pp.FirstLine == 0 {
			b.s(` w:firstLine="`)
			b.i(pp.FirstLine)
			b.s(`"`)
		} else if pp.FirstLine < 0 {
			b.s(` w:hanging="`)
			b.i(-pp.FirstLine)
			b.s(`"`)
		}
		b.s(`/>`)
	}
	if pp.NotContextual {
		b.s(`<w:contextualSpacing w:val="0"/>`)
	}
	if al := pp.Align; al != "" {
		// In a right-to-left paragraph Word reads "left" as the leading
		// edge, so physical alignment has to be mirrored.
		if pp.Bidi {
			switch al {
			case "left":
				al = "right"
			case "right":
				al = "left"
			}
		}
		b.s(`<w:jc w:val="`, al, `"/>`)
	}
	if pp.MarkFont != "" || pp.MarkHalfPt > 0 {
		d.runProps(&model.RunProps{Font: pp.MarkFont, SizeHalfPt: pp.MarkHalfPt}, false)
	}
	if pp.Section != nil {
		d.sectPr(pp.Section)
	}
	if b.Len() == empty {
		b.Truncate(mark)
	} else {
		b.s(`</w:pPr>`)
	}
	if d.noteMark {
		d.footnoteMark()
		d.noteMark = false
	}
	toc := d.tocEntries[p]
	if toc != nil {
		d.bookmarks++
		b.s(`<w:bookmarkStart w:id="`)
		b.i(d.bookmarks)
		b.s(`" w:name="`, toc.bookmark, `"/>`)
	}
	id := d.bookmarks
	d.inlines(p.Inlines, false)
	if toc != nil {
		b.s(`<w:bookmarkEnd w:id="`)
		b.i(id)
		b.s(`"/>`)
	}
	b.s(`</w:p>`)
}

func (d *docWriter) inlines(ins []model.Inline, inLink bool) {
	b := &d.b
	for _, in := range ins {
		switch v := in.(type) {
		case *model.Text:
			if v.Text == "" {
				continue
			}
			b.s(`<w:r>`)
			d.runProps(&v.Props, inLink)
			d.runText(v.Text)
			b.s(`</w:r>`)
		case *model.LineBreak:
			b.s(`<w:r><w:br/></w:r>`)
		case *model.Field:
			// Each run has the formatting, which Word gives the result
			// when it updates the field. It drops that of a w:fldSimple.
			run := func(inner ...string) {
				b.s(`<w:r>`)
				d.runProps(&v.Props, inLink)
				b.s(inner...)
				b.s(`</w:r>`)
			}
			run(`<w:fldChar w:fldCharType="begin"/>`)
			run(`<w:instrText xml:space="preserve"> `, v.Code, ` </w:instrText>`)
			run(`<w:fldChar w:fldCharType="separate"/>`)
			if v.Text != "" {
				b.s(`<w:r>`)
				d.runProps(&v.Props, inLink)
				d.runText(v.Text)
				b.s(`</w:r>`)
			}
			run(`<w:fldChar w:fldCharType="end"/>`)
		case *model.FootnoteRef:
			b.s(`<w:r><w:rPr><w:rStyle w:val="`, d.sid(model.StyleFootnoteRef), `"/></w:rPr><w:footnoteReference w:id="`)
			b.i(v.ID)
			b.s(`"/></w:r>`)
		case *model.Bookmark:
			d.bookmarks++
			b.s(`<w:bookmarkStart w:id="`)
			b.i(d.bookmarks)
			b.s(`" w:name="`)
			b.esc(v.Name)
			b.s(`"/>`)
			if v.Open {
				d.openBookmarks[v.Name] = d.bookmarks
				continue
			}
			b.s(`<w:bookmarkEnd w:id="`)
			b.i(d.bookmarks)
			b.s(`"/>`)
		case *model.BookmarkEnd:
			b.s(`<w:bookmarkEnd w:id="`)
			b.i(d.openBookmarks[v.Name])
			b.s(`"/>`)
		case *model.Image:
			d.image(v)
		case *model.Link:
			if inLink || (v.URL == "" && v.Anchor == "") {
				d.inlines(v.Inlines, inLink)
				continue
			}
			b.s(`<w:hyperlink`)
			if v.Anchor != "" {
				b.s(` w:anchor="`)
				b.esc(v.Anchor)
				b.s(`"`)
			} else {
				id, ok := d.linkIDs[v.URL]
				if !ok {
					id = d.addRel(relHyperlink, v.URL, true)
					d.linkIDs[v.URL] = id
				}
				b.s(` r:id="`, id, `"`)
			}
			if v.Tooltip != "" {
				b.s(` w:tooltip="`)
				b.esc(v.Tooltip)
				b.s(`"`)
			}
			b.s(` w:history="1">`)
			d.inlines(v.Inlines, true)
			b.s(`</w:hyperlink>`)
		}
	}
}

func (b *buf) toggle(name string, t model.Tri) {
	switch t {
	case model.On:
		b.s(`<w:`, name, `/>`)
	case model.Off:
		b.s(`<w:`, name, ` w:val="0"/>`)
	}
}

func validLang(s string) bool {
	if s == "" || len(s) > 35 {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		if !((c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9') || c == '-') {
			return false
		}
	}
	return true
}

func (b *buf) numPr(id, level int) {
	b.s(`<w:numPr><w:ilvl w:val="`)
	b.i(level)
	b.s(`"/><w:numId w:val="`)
	b.i(id)
	b.s(`"/></w:numPr>`)
}

// runProps writes w:rPr. The children are in the order the schema lists them.
func (d *docWriter) runProps(rp *model.RunProps, inLink bool) {
	b := &d.b
	style, font := rp.Style, rp.Font
	if inLink {
		// A run takes one character style. The link wins, so code inside a
		// link keeps its monospaced font directly.
		if style == model.StyleVerbatimChar && font == "" {
			font = model.MonoFont
		}
		style = model.StyleHyperlink
	}
	mark := b.Len()
	b.s(`<w:rPr>`)
	empty := b.Len()
	if style != "" {
		b.s(`<w:rStyle w:val="`)
		b.esc(d.sid(style))
		b.s(`"/>`)
	}
	if font != "" {
		b.s(`<w:rFonts w:ascii="`)
		b.esc(font)
		b.s(`" w:hAnsi="`)
		b.esc(font)
		b.s(`" w:eastAsia="`)
		b.esc(font)
		b.s(`" w:cs="`)
		b.esc(font)
		b.s(`"/>`)
	}
	b.toggle("b", rp.Bold)
	b.toggle("bCs", rp.Bold)
	b.toggle("i", rp.Italic)
	b.toggle("iCs", rp.Italic)
	b.toggle("caps", rp.Caps)
	b.toggle("smallCaps", rp.SmallCaps)
	if rp.DoubleStrike && rp.Strike == model.On {
		b.toggle("dstrike", rp.Strike)
	} else {
		b.toggle("strike", rp.Strike)
	}
	if rp.Color != "" {
		b.s(`<w:color w:val="`, rp.Color, `"/>`)
	}
	if rp.Spacing != 0 {
		b.s(`<w:spacing w:val="`)
		b.i(rp.Spacing)
		b.s(`"/>`)
	}
	if rp.SizeHalfPt > 0 {
		b.s(`<w:sz w:val="`)
		b.i(rp.SizeHalfPt)
		b.s(`"/><w:szCs w:val="`)
		b.i(rp.SizeHalfPt)
		b.s(`"/>`)
	}
	switch rp.Underline {
	case model.On:
		style := rp.UnderlineStyle
		if style == "" {
			style = "single"
		}
		b.s(`<w:u w:val="`, style, `"`)
		if rp.UnderlineColor != "" {
			b.s(` w:color="`, rp.UnderlineColor, `"`)
		}
		b.s(`/>`)
	case model.Off:
		b.s(`<w:u w:val="none"/>`)
	}
	if rp.Shade != "" {
		b.s(`<w:shd w:val="clear" w:color="auto" w:fill="`, rp.Shade, `"/>`)
	}
	switch rp.Vert {
	case model.VertSuper:
		b.s(`<w:vertAlign w:val="superscript"/>`)
	case model.VertSub:
		b.s(`<w:vertAlign w:val="subscript"/>`)
	}
	if rp.RTL {
		b.s(`<w:rtl/>`)
	}
	if validLang(rp.Lang) {
		if rp.RTL {
			b.s(`<w:lang w:bidi="`, rp.Lang, `"/>`)
		} else {
			b.s(`<w:lang w:val="`, rp.Lang, `"/>`)
		}
	}
	if b.Len() == empty {
		b.Truncate(mark)
	} else {
		b.s(`</w:rPr>`)
	}
}

// runText writes the text of a run. Newlines become line breaks and tabs
// become tab elements.
func (d *docWriter) runText(s string) {
	b := &d.b
	for len(s) > 0 {
		i := strings.IndexAny(s, "\n\t")
		seg := s
		if i >= 0 {
			seg = s[:i]
		}
		if seg != "" {
			if seg[0] == ' ' || seg[len(seg)-1] == ' ' {
				b.s(`<w:t xml:space="preserve">`)
			} else {
				b.s(`<w:t>`)
			}
			b.esc(seg)
			b.s(`</w:t>`)
		}
		if i < 0 {
			return
		}
		if s[i] == '\n' {
			b.s(`<w:br/>`)
		} else {
			b.s(`<w:tab/>`)
		}
		s = s[i+1:]
	}
}

// mediaFor returns the media part for an image, adding it to the package
// on first use, and the id of this part's relationship to it.
func (d *docWriter) mediaFor(data *model.ImageData) (*media, string) {
	m := d.mediaByID[data]
	if m == nil {
		m = &media{data: data, name: "image" + strconv.Itoa(len(d.media)+1) + "." + data.Ext}
		d.media = append(d.media, m)
		d.mediaByID[data] = m
	}
	rid, ok := d.mediaRIDs[m]
	if !ok {
		rid = d.addRel(relImage, "media/"+m.name, false)
		d.mediaRIDs[m] = rid
	}
	return m, rid
}

// svgBlipExt is the extension, from Office 2016, that attaches an SVG part to
// a picture. Readers that do not know it show the PNG the picture names.
const svgBlipExt = `<a:extLst><a:ext uri="{96DAC541-7B7A-43D3-8B79-37D633B846F1}">` +
	`<asvg:svgBlip xmlns:asvg="http://schemas.microsoft.com/office/drawing/2016/SVG/main" r:embed="`

func (d *docWriter) image(img *model.Image) {
	if img.Data == nil {
		return
	}
	m, rid := d.mediaFor(img.Data)
	var svgRID string
	if img.SVG != nil {
		_, svgRID = d.mediaFor(img.SVG)
	}
	d.drawings++
	b := &d.b
	b.s(`<w:r><w:drawing><wp:inline distT="0" distB="0" distL="0" distR="0"><wp:extent cx="`)
	b.i64(img.Width)
	b.s(`" cy="`)
	b.i64(img.Height)
	b.s(`"/><wp:effectExtent l="0" t="0" r="0" b="0"/><wp:docPr id="`)
	b.i(d.drawings)
	b.s(`" name="Picture `)
	b.i(d.drawings)
	b.s(`" descr="`)
	b.esc(img.Alt)
	b.s(`"/><wp:cNvGraphicFramePr><a:graphicFrameLocks noChangeAspect="1"/></wp:cNvGraphicFramePr>`,
		`<a:graphic><a:graphicData uri="`, nsPic, `"><pic:pic><pic:nvPicPr><pic:cNvPr id="`)
	b.i(d.drawings)
	b.s(`" name="`, m.name, `"/><pic:cNvPicPr/></pic:nvPicPr><pic:blipFill><a:blip r:embed="`, rid)
	if svgRID != "" {
		b.s(`">`, svgBlipExt, svgRID, `"/></a:ext></a:extLst></a:blip>`)
	} else {
		b.s(`"/>`)
	}
	b.s(`<a:stretch><a:fillRect/></a:stretch></pic:blipFill><pic:spPr><a:xfrm><a:off x="0" y="0"/><a:ext cx="`)
	b.i64(img.Width)
	b.s(`" cy="`)
	b.i64(img.Height)
	b.s(`"/></a:xfrm><a:prstGeom prst="rect"><a:avLst/></a:prstGeom></pic:spPr></pic:pic>`,
		`</a:graphicData></a:graphic></wp:inline></w:drawing></w:r>`)
}

func (b *buf) border(name string, br model.Border) {
	if br.Style == "" {
		return
	}
	if br.Style == model.BorderNil {
		b.s(`<w:`, name, ` w:val="nil"/>`)
		return
	}
	color := br.Color
	if color == "" {
		color = "auto"
	}
	b.s(`<w:`, name, ` w:val="`, br.Style, `" w:sz="`)
	b.i(br.Size)
	b.s(`" w:space="`)
	b.i(br.Space)
	b.s(`" w:color="`, color, `"/>`)
}

var sideNames = [4]string{model.Top: "top", model.Left: "left", model.Bottom: "bottom", model.Right: "right"}

func (b *buf) borders(elem string, bs *[4]model.Border) {
	if bs == nil {
		return
	}
	b.s(`<w:`, elem, `>`)
	for i, name := range sideNames {
		b.border(name, bs[i])
	}
	b.s(`</w:`, elem, `>`)
}

// margins writes cell margins, leaving out the sides that are -1 (the
// table's or the style's), and the element altogether if all are.
func (b *buf) margins(elem string, m *[4]int) {
	if m == nil || *m == model.NoMargins {
		return
	}
	b.s(`<w:`, elem, `>`)
	for i, name := range sideNames {
		if m[i] < 0 {
			continue
		}
		b.s(`<w:`, name, ` w:w="`)
		b.i(m[i])
		b.s(`" w:type="dxa"/>`)
	}
	b.s(`</w:`, elem, `>`)
}

// mirror swaps the left and right sides of a right-to-left table, where Word
// reads them as the start and the end. That is so for borders, but not for cell
// margins, which stay on their side of the page (measured in Word 16).
func mirror[T any](s *[4]T, bidi bool) *[4]T {
	if s == nil || !bidi {
		return s
	}
	m := *s
	m[model.Left], m[model.Right] = m[model.Right], m[model.Left]
	return &m
}

func (d *docWriter) table(t *model.Table) {
	b := &d.b
	b.s(`<w:tbl><w:tblPr>`)
	if t.Style != "" {
		b.s(`<w:tblStyle w:val="`)
		b.esc(d.sid(t.Style))
		b.s(`"/>`)
	}
	if t.BidiVisual {
		b.s(`<w:bidiVisual/>`)
	}
	if t.Width > 0 {
		b.s(`<w:tblW w:w="`)
		b.i(t.Width)
		b.s(`" w:type="dxa"/>`)
	} else {
		b.s(`<w:tblW w:w="0" w:type="auto"/>`)
	}
	if al := t.Align; al != "" {
		if t.BidiVisual && al == "right" {
			al = "left"
		}
		b.s(`<w:jc w:val="`, al, `"/>`)
	}
	if t.Indent > 0 && t.Align == "" {
		b.s(`<w:tblInd w:w="`)
		b.i(t.Indent)
		b.s(`" w:type="dxa"/>`)
	}
	b.borders("tblBorders", mirror(t.Borders, t.BidiVisual))
	if t.Fixed {
		b.s(`<w:tblLayout w:type="fixed"/>`)
	}
	b.margins("tblCellMar", t.CellMargins)
	b.s(`</w:tblPr><w:tblGrid>`)
	for _, w := range t.Cols {
		b.s(`<w:gridCol w:w="`)
		b.i(w)
		b.s(`"/>`)
	}
	b.s(`</w:tblGrid>`)
	for i := range t.Rows {
		row := &t.Rows[i]
		b.s(`<w:tr>`)
		if row.Header || row.CantSplit || row.Height > 0 {
			b.s(`<w:trPr>`)
			if row.CantSplit {
				b.s(`<w:cantSplit/>`)
			}
			if row.Height > 0 {
				b.s(`<w:trHeight w:val="`)
				b.i(row.Height)
				b.s(`" w:hRule="atLeast"/>`)
			}
			if row.Header {
				b.s(`<w:tblHeader/>`)
			}
			b.s(`</w:trPr>`)
		}
		for j := range row.Cells {
			cell := &row.Cells[j]
			b.s(`<w:tc><w:tcPr>`)
			if cell.Width > 0 {
				b.s(`<w:tcW w:w="`)
				b.i(cell.Width)
				b.s(`" w:type="dxa"/>`)
			} else {
				b.s(`<w:tcW w:w="0" w:type="auto"/>`)
			}
			if cell.ColSpan > 1 {
				b.s(`<w:gridSpan w:val="`)
				b.i(cell.ColSpan)
				b.s(`"/>`)
			}
			switch cell.VMerge {
			case model.VMergeRestart:
				b.s(`<w:vMerge w:val="restart"/>`)
			case model.VMergeContinue:
				b.s(`<w:vMerge/>`)
			}
			b.borders("tcBorders", mirror(cell.Borders, t.BidiVisual))
			if cell.Shade != "" {
				b.s(`<w:shd w:val="clear" w:color="auto" w:fill="`, cell.Shade, `"/>`)
			}
			b.margins("tcMar", cell.Margins)
			if cell.VAlign != "" {
				b.s(`<w:vAlign w:val="`, cell.VAlign, `"/>`)
			}
			b.s(`</w:tcPr>`)
			d.blocks(cell.Blocks, true)
			b.s(`</w:tc>`)
		}
		b.s(`</w:tr>`)
	}
	b.s(`</w:tbl>`)
}
