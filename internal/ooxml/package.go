package ooxml

import (
	"archive/zip"
	"hash/crc32"
	"io"
	"strconv"
	"time"

	"github.com/gomcpgo/htmltodocx/internal/model"
)

// Options controls the parts of the package that do not come from the
// document model.
type Options struct {
	// Page is the setup of the plain pages, and Named that of each named
	// page in use.
	Page
	Named map[string]Page
	// Reference, if set, is a reference document whose styles, headers
	// and other parts the output takes on.
	Reference *Reference
	Created   time.Time
}

// Page is the setup of the pages of a section. Lengths are in twips.
type Page struct {
	PageWidth    int
	PageHeight   int
	Landscape    bool
	MarginTop    int
	MarginRight  int
	MarginBottom int
	MarginLeft   int
	// HeaderDist and FooterDist are the distances of the header and the
	// footer from the edge of the page.
	HeaderDist, FooterDist int
	Gutter                 int
}

// Write writes doc to w as a .docx package.
func Write(w io.Writer, doc *model.Document, opt Options) error {
	ref := opt.Reference
	state := newPkgState()
	state.page, state.named, state.firstSection = opt.Page, opt.Named, doc.Sections[0]
	ownHeaders, evenOdd := false, false
	for _, s := range doc.Sections {
		for _, h := range s.Headers {
			ownHeaders = true
			evenOdd = evenOdd || h.Type == "even"
		}
	}
	d := newDocWriter(state)
	// Fixed relationships come first so their IDs are stable.
	d.addRel(relStyles, "styles.xml", false)
	d.addRel(relSettings, "settings.xml", false)

	if opt.Reference != nil {
		doc.StyleNums = nil
	}
	styles := stylesXML(doc)
	hasNums := len(doc.Nums) > 0
	var numbering []byte
	var extra []part // parts copied from the reference
	if ref != nil {
		state.reference = true
		if ref.Styles != nil {
			merged, idMap, err := mergeStyles(ref.Styles, styles)
			if err != nil {
				return err
			}
			styles, state.styleMap = merged, idMap
		}
		if ref.numParts != nil {
			state.numOffset = ref.numMax
			abs, nums := newDocWriter(state).numbering(doc.Nums, ref.numAbs, false)
			numbering = mergeNumbering(ref.numParts, abs, nums)
			hasNums = true
			extra = append(extra, relsPart("numbering.xml", ref.Numbering.rels)...)
		}
		// Ids in the copied headers stay unique.
		state.drawings, state.bookmarks = ref.maxDraw, ref.maxBkmk
		copyPart := func(p *refPart, typ, ct string) string {
			extra = append(extra, part{name: "word/" + p.name, data: p.data, contentType: ct})
			extra = append(extra, relsPart(p.name, p.rels)...)
			return d.addRel(typ, p.name, false)
		}
		if ref.Theme != nil {
			copyPart(ref.Theme, relTheme, ctTheme)
		}
		if ref.FontTable != nil {
			copyPart(ref.FontTable, relFontTable, ctFontTable)
		}
		var sect buf
		// The headers and footers of the HTML replace those of the
		// reference document.
		for _, h := range ref.HdrFtr {
			if ownHeaders {
				break
			}
			kind, typ, ct := "header", relHeader, ctHeader
			if h.footer {
				kind, typ, ct = "footer", relFooter, ctFooter
			}
			rid := copyPart(h.part, typ, ct)
			sect.s(`<w:`, kind, `Reference w:type="`, h.typ, `" r:id="`, rid, `"/>`)
			if h.typ == "even" {
				evenOdd = ref.EvenOdd
			}
		}
		state.sectExtra = string(sect.Bytes())
		state.titlePg = ref.TitlePg && len(ref.HdrFtr) > 0 && !ownHeaders
		for _, f := range ref.files {
			extra = append(extra, part{name: "word/" + f.name, data: f.data, ext: f.ext, stored: true})
		}
	}
	if hasNums && numbering == nil {
		abs, nums := newDocWriter(state).numbering(doc.Nums, 0, ref == nil)
		var b buf
		b.s(xmlHeader, `<w:numbering xmlns:w="`, nsW, `">`, string(abs), string(nums), `</w:numbering>`)
		numbering = b.Bytes()
	}
	if hasNums {
		d.addRel(relNumbering, "numbering.xml", false)
	}
	hasNotes := len(doc.Footnotes) > 0
	if hasNotes {
		d.addRel(relFootnotes, "footnotes.xml", false)
	}
	var headers []part
	state.headerRefs, headers = d.headerParts(doc, evenOdd)
	extra = append(extra, headers...)
	d.document(doc)
	// The footnotes are written after the document, which numbers the
	// bookmarks and pictures they share ids with.
	if hasNotes {
		fw := newDocWriter(state)
		fw.footnotes(doc.Footnotes)
		extra = append(extra, part{name: "word/footnotes.xml", data: fw.b.Bytes(), contentType: ctFootnotes})
		extra = append(extra, relsPart("footnotes.xml", fw.rels)...)
	}
	if hasNums {
		extra = append(extra, part{name: "word/numbering.xml", data: numbering, contentType: ctNumbering})
	}

	zw := zip.NewWriter(w)
	created := opt.Created.UTC()
	add := func(name string, data []byte, method uint16) error {
		var fw io.Writer
		var err error
		if method == zip.Store {
			// A stored entry needs its sizes and checksum in front of the
			// data. CreateHeader writes them after it, in a data descriptor,
			// and nothing in stored data marks where it ends, so readers
			// that go through the file in order (LibreOffice) reject it.
			fh := &zip.FileHeader{
				Name:               name,
				Method:             zip.Store,
				CreatorVersion:     20,
				ReaderVersion:      20,
				CRC32:              crc32.ChecksumIEEE(data),
				CompressedSize64:   uint64(len(data)),
				UncompressedSize64: uint64(len(data)),
			}
			fh.ModifiedDate, fh.ModifiedTime = msDosTime(created)
			fw, err = zw.CreateRaw(fh)
		} else {
			fw, err = zw.CreateHeader(&zip.FileHeader{Name: name, Method: method, Modified: created})
		}
		if err != nil {
			return err
		}
		_, err = fw.Write(data)
		return err
	}
	parts := []struct {
		name string
		data []byte
	}{
		{"[Content_Types].xml", contentTypes(state, extra)},
		{"_rels/.rels", packageRels()},
		{"word/document.xml", d.b.Bytes()},
		{"word/_rels/document.xml.rels", documentRels(d.rels)},
		{"word/styles.xml", styles},
		{"word/settings.xml", settingsXML(hasNotes, evenOdd)},
		{"docProps/core.xml", coreXML(&doc.Meta, created)},
		{"docProps/app.xml", appXML()},
	}
	for _, p := range parts {
		if err := add(p.name, p.data, zip.Deflate); err != nil {
			return err
		}
	}
	for _, p := range extra {
		method := uint16(zip.Deflate)
		if p.stored {
			method = zip.Store
		}
		if err := add(p.name, p.data, method); err != nil {
			return err
		}
	}
	for _, m := range state.media {
		if err := add("word/media/"+m.name, m.data.Bytes, zip.Store); err != nil {
			return err
		}
	}
	return zw.Close()
}

// msDosTime returns t as the date and time fields of a zip header, which
// CreateRaw, unlike CreateHeader, does not fill in from Modified.
func msDosTime(t time.Time) (date, tm uint16) {
	date = uint16(t.Day() + int(t.Month())<<5 + (t.Year()-1980)<<9)
	tm = uint16(t.Second()/2 + t.Minute()<<5 + t.Hour()<<11)
	return date, tm
}

// part is a part of the package beyond the fixed ones. A part with a
// content type gets an override; one with an extension instead is a file
// such as a picture, whose type goes by its extension.
type part struct {
	name        string
	data        []byte
	contentType string
	ext         string
	stored      bool // already compressed, such as a picture
}

const (
	ctNumbering = "application/vnd.openxmlformats-officedocument.wordprocessingml.numbering+xml"
	ctFootnotes = "application/vnd.openxmlformats-officedocument.wordprocessingml.footnotes+xml"
)

// relsPart returns the relationships part of a part under word/, if it has
// any relationships.
func relsPart(name string, rels []relationship) []part {
	if len(rels) == 0 {
		return nil
	}
	return []part{{name: "word/" + relsName(name), data: documentRels(rels)}}
}

func contentTypes(d *pkgState, extra []part) []byte {
	var b buf
	b.s(xmlHeader, `<Types xmlns="`, nsContentTypes, `">`,
		`<Default Extension="rels" ContentType="application/vnd.openxmlformats-package.relationships+xml"/>`,
		`<Default Extension="xml" ContentType="application/xml"/>`)
	seen := map[string]bool{}
	def := func(ext, ct string) {
		if !seen[ext] {
			seen[ext] = true
			b.s(`<Default Extension="`, ext, `" ContentType="`, ct, `"/>`)
		}
	}
	for _, m := range d.media {
		def(m.data.Ext, m.data.ContentType)
	}
	for _, p := range extra {
		if p.ext != "" {
			def(p.ext, copiedContentTypes[p.ext])
		}
	}
	const wml = "application/vnd.openxmlformats-officedocument.wordprocessingml."
	b.s(`<Override PartName="/word/document.xml" ContentType="`, wml, `document.main+xml"/>`,
		`<Override PartName="/word/styles.xml" ContentType="`, wml, `styles+xml"/>`,
		`<Override PartName="/word/settings.xml" ContentType="`, wml, `settings+xml"/>`)
	for _, p := range extra {
		if p.contentType != "" {
			b.s(`<Override PartName="/`, p.name, `" ContentType="`, p.contentType, `"/>`)
		}
	}
	b.s(`<Override PartName="/docProps/core.xml" ContentType="application/vnd.openxmlformats-package.core-properties+xml"/>`,
		`<Override PartName="/docProps/app.xml" ContentType="application/vnd.openxmlformats-officedocument.extended-properties+xml"/>`,
		`</Types>`)
	return b.Bytes()
}

func packageRels() []byte {
	var b buf
	b.s(xmlHeader, `<Relationships xmlns="`, nsPkgRels, `">`,
		`<Relationship Id="rId1" Type="`, relDocument, `" Target="word/document.xml"/>`,
		`<Relationship Id="rId2" Type="`, relCore, `" Target="docProps/core.xml"/>`,
		`<Relationship Id="rId3" Type="`, relApp, `" Target="docProps/app.xml"/>`,
		`</Relationships>`)
	return b.Bytes()
}

func documentRels(rels []relationship) []byte {
	var b buf
	b.s(xmlHeader, `<Relationships xmlns="`, nsPkgRels, `">`)
	for _, r := range rels {
		b.s(`<Relationship Id="`, r.id, `" Type="`, r.typ, `" Target="`)
		b.esc(r.target)
		b.s(`"`)
		if r.external {
			b.s(` TargetMode="External"`)
		}
		b.s(`/>`)
	}
	b.s(`</Relationships>`)
	return b.Bytes()
}

func settingsXML(hasNotes, evenOdd bool) []byte {
	var b buf
	b.s(xmlHeader, `<w:settings xmlns:w="`, nsW, `">`,
		`<w:zoom w:percent="100"/>`,
		`<w:defaultTabStop w:val="720"/>`)
	if evenOdd {
		b.s(`<w:evenAndOddHeaders/>`)
	}
	b.s(`<w:characterSpacingControl w:val="doNotCompress"/>`)
	if hasNotes {
		b.s(`<w:footnotePr><w:footnote w:id="-1"/><w:footnote w:id="0"/></w:footnotePr>`)
	}
	// Without this Word opens the file in compatibility mode.
	b.s(`<w:compat><w:compatSetting w:name="compatibilityMode" w:uri="http://schemas.microsoft.com/office/word" w:val="15"/></w:compat>`,
		`</w:settings>`)
	return b.Bytes()
}

func coreXML(m *model.Meta, created time.Time) []byte {
	var b buf
	b.s(xmlHeader, `<cp:coreProperties`,
		` xmlns:cp="http://schemas.openxmlformats.org/package/2006/metadata/core-properties"`,
		` xmlns:dc="http://purl.org/dc/elements/1.1/"`,
		` xmlns:dcterms="http://purl.org/dc/terms/"`,
		` xmlns:xsi="http://www.w3.org/2001/XMLSchema-instance">`)
	field := func(tag, val string) {
		if val != "" {
			b.s(`<`, tag, `>`)
			b.esc(val)
			b.s(`</`, tag, `>`)
		}
	}
	field("dc:title", m.Title)
	field("dc:subject", m.Subject)
	field("dc:creator", m.Author)
	field("cp:keywords", m.Keywords)
	field("dc:description", m.Description)
	if validLang(m.Lang) {
		field("dc:language", m.Lang)
	}
	stamp := created.Format("2006-01-02T15:04:05Z")
	b.s(`<dcterms:created xsi:type="dcterms:W3CDTF">`, stamp, `</dcterms:created>`,
		`<dcterms:modified xsi:type="dcterms:W3CDTF">`, stamp, `</dcterms:modified>`,
		`</cp:coreProperties>`)
	return b.Bytes()
}

func appXML() []byte {
	var b buf
	b.s(xmlHeader, `<Properties xmlns="http://schemas.openxmlformats.org/officeDocument/2006/extended-properties">`,
		`<Application>htmltodocx</Application></Properties>`)
	return b.Bytes()
}

// ---- numbering ----

// numbering writes the list definitions and the list instances of the
// document, with absOff added to the ids of the definitions and numOff to
// those of the instances. Definitions are tied to heading styles only where
// linked says that the styles are ours.
func (d *docWriter) numbering(nums []model.NumDef, absOff int, linked bool) (abstracts, instances []byte) {
	b := &d.b
	ids := map[*model.NumScheme]int{}
	for _, n := range nums {
		if _, ok := ids[n.Scheme]; ok {
			continue
		}
		id := len(ids) + absOff
		ids[n.Scheme] = id
		b.s(`<w:abstractNum w:abstractNumId="`)
		b.i(id)
		kind := "hybridMultilevel"
		if n.Scheme.Multi {
			kind = "multilevel"
		}
		b.s(`"><w:multiLevelType w:val="`, kind, `"/>`)
		for i := range n.Scheme.Levels {
			if l := &n.Scheme.Levels[i]; l.Format != "" {
				d.numLevel(i, l, linked)
			}
		}
		b.s(`</w:abstractNum>`)
	}
	split := b.Len()
	for _, n := range nums {
		b.s(`<w:num w:numId="`)
		b.i(n.ID + d.numOffset)
		b.s(`"><w:abstractNumId w:val="`)
		b.i(ids[n.Scheme])
		b.s(`"/>`)
		for i, start := range n.Starts {
			if start >= 0 {
				b.s(`<w:lvlOverride w:ilvl="`)
				b.i(i)
				b.s(`"><w:startOverride w:val="`)
				b.i(start)
				b.s(`"/></w:lvlOverride>`)
			}
		}
		b.s(`</w:num>`)
	}
	return b.Bytes()[:split], b.Bytes()[split:]
}

// numLevel writes w:lvl. The children are in the order the schema lists them.
func (d *docWriter) numLevel(i int, l *model.NumLevel, linked bool) {
	b := &d.b
	b.s(`<w:lvl w:ilvl="`)
	b.i(i)
	b.s(`"><w:start w:val="`)
	b.i(l.Start)
	b.s(`"/><w:numFmt w:val="`, string(l.Format), `"/>`)
	if l.Style != "" && linked {
		b.s(`<w:pStyle w:val="`, d.sid(l.Style), `"/>`)
	}
	if l.Legal {
		b.s(`<w:isLgl/>`)
	}
	if l.Suffix != "" {
		b.s(`<w:suff w:val="`, l.Suffix, `"/>`)
	}
	b.s(`<w:lvlText w:val="`)
	b.esc(l.Text)
	b.s(`"/><w:lvlJc w:val="left"/><w:pPr>`)
	if l.Tab > 0 {
		b.s(`<w:tabs><w:tab w:val="left" w:pos="`)
		b.i(l.Tab)
		b.s(`"/></w:tabs>`)
	}
	b.s(`<w:ind w:left="`)
	b.i(l.Left)
	if l.First > 0 {
		b.s(`" w:firstLine="`)
		b.i(l.First)
	} else {
		b.s(`" w:hanging="`)
		b.i(-l.First)
	}
	b.s(`"/></w:pPr>`)
	d.runProps(&l.Props, false)
	b.s(`</w:lvl>`)
}

// ---- styles ----

func halfPt(pt float64) string { return strconv.Itoa(int(pt*2 + 0.5)) }

// stylesXML builds the default stylesheet. It is written for this library
// from the WordprocessingML specification; the style names are Word's
// standard built-in names so that Word's style gallery, navigation pane and
// table of contents recognise them.
func stylesXML(doc *model.Document) []byte {
	lang := doc.Meta.Lang
	if !validLang(lang) {
		lang = "en-US"
	}
	def := doc.Defaults
	scale := def.Scale()
	var b buf
	b.s(xmlHeader, `<w:styles xmlns:w="`, nsW, `">`)

	base := halfPt(model.BaseSizePt * scale)
	font := def.Font
	if font == "" {
		font = model.BodyFont
	}
	line := def.Line
	if line == 0 {
		line = 264
	}
	b.s(`<w:docDefaults><w:rPrDefault><w:rPr><w:rFonts w:ascii="`)
	b.esc(font)
	b.s(`" w:hAnsi="`)
	b.esc(font)
	b.s(`" w:eastAsia="`)
	b.esc(font)
	b.s(`" w:cs="`)
	b.esc(font)
	b.s(`"/>`)
	if def.Color != "" {
		b.s(`<w:color w:val="`, def.Color, `"/>`)
	}
	b.s(`<w:sz w:val="`, base, `"/><w:szCs w:val="`, base, `"/>`,
		`<w:lang w:val="`, lang, `"/>`,
		`</w:rPr></w:rPrDefault>`,
		`<w:pPrDefault><w:pPr><w:spacing w:after="`, strconv.Itoa(model.SpaceAfter), `" w:line="`, strconv.Itoa(line), `" w:lineRule="auto"/></w:pPr></w:pPrDefault>`,
		`</w:docDefaults>`)

	// Defaults for each style type.
	b.s(`<w:style w:type="paragraph" w:default="1" w:styleId="Normal"><w:name w:val="Normal"/><w:qFormat/></w:style>`,
		`<w:style w:type="character" w:default="1" w:styleId="DefaultParagraphFont"><w:name w:val="Default Paragraph Font"/>`,
		`<w:uiPriority w:val="1"/><w:semiHidden/><w:unhideWhenUsed/></w:style>`,
		`<w:style w:type="table" w:default="1" w:styleId="TableNormal"><w:name w:val="Normal Table"/>`,
		`<w:uiPriority w:val="99"/><w:semiHidden/><w:unhideWhenUsed/>`,
		`<w:tblPr><w:tblInd w:w="0" w:type="dxa"/><w:tblCellMar>`,
		`<w:top w:w="0" w:type="dxa"/><w:left w:w="108" w:type="dxa"/><w:bottom w:w="0" w:type="dxa"/><w:right w:w="108" w:type="dxa"/>`,
		`</w:tblCellMar></w:tblPr></w:style>`,
		`<w:style w:type="numbering" w:default="1" w:styleId="NoList"><w:name w:val="No List"/>`,
		`<w:uiPriority w:val="99"/><w:semiHidden/><w:unhideWhenUsed/></w:style>`)

	// Headings.
	for i := 0; i < 6; i++ {
		n := strconv.Itoa(i + 1)
		size := halfPt(model.HeadingSizePt[i] * scale)
		b.s(`<w:style w:type="paragraph" w:styleId="`, model.StyleHeadingPrefix, n, `"><w:name w:val="heading `, n, `"/>`,
			`<w:basedOn w:val="Normal"/><w:next w:val="Normal"/><w:uiPriority w:val="9"/><w:qFormat/>`,
			`<w:pPr><w:keepNext/><w:keepLines/>`)
		if num, ok := doc.StyleNums[model.StyleHeadingPrefix+n]; ok {
			b.numPr(num.ID, num.Level)
		}
		b.s(`<w:spacing w:before="`, strconv.Itoa(model.HeadingSpaceBefore[i]), `" w:after="`, strconv.Itoa(model.HeadingSpaceAfter), `"/>`,
			`<w:outlineLvl w:val="`, strconv.Itoa(i), `"/></w:pPr>`,
			`<w:rPr><w:b/><w:bCs/>`)
		if i == 5 {
			b.s(`<w:i/><w:iCs/>`)
		}
		b.s(`<w:sz w:val="`, size, `"/><w:szCs w:val="`, size, `"/></w:rPr></w:style>`)
	}

	code := halfPt(model.CodeSizePt * scale)
	caption := halfPt(10 * scale)
	b.s(
		// Block quote.
		`<w:style w:type="paragraph" w:styleId="`, model.StyleQuote, `"><w:name w:val="Quote"/>`,
		`<w:basedOn w:val="Normal"/><w:uiPriority w:val="29"/><w:qFormat/>`,
		`<w:pPr><w:ind w:left="720" w:right="720"/></w:pPr></w:style>`,

		// Code block.
		`<w:style w:type="paragraph" w:styleId="`, model.StyleSourceCode, `"><w:name w:val="Source Code"/>`,
		`<w:basedOn w:val="Normal"/><w:qFormat/>`,
		`<w:pPr><w:shd w:val="clear" w:color="auto" w:fill="F5F5F5"/><w:spacing w:line="240" w:lineRule="auto"/></w:pPr>`,
		`<w:rPr><w:rFonts w:ascii="`, model.MonoFont, `" w:hAnsi="`, model.MonoFont, `" w:eastAsia="`, model.MonoFont, `" w:cs="`, model.MonoFont, `"/>`,
		`<w:noProof/><w:sz w:val="`, code, `"/><w:szCs w:val="`, code, `"/></w:rPr></w:style>`,

		// Captions of figures and tables.
		`<w:style w:type="paragraph" w:styleId="`, model.StyleCaption, `"><w:name w:val="caption"/>`,
		`<w:basedOn w:val="Normal"/><w:next w:val="Normal"/><w:uiPriority w:val="35"/><w:qFormat/>`,
		`<w:pPr><w:spacing w:after="`, strconv.Itoa(model.CaptionSpaceAfter), `"/></w:pPr>`,
		`<w:rPr><w:i/><w:iCs/><w:sz w:val="`, caption, `"/><w:szCs w:val="`, caption, `"/></w:rPr></w:style>`,

		// List items sit closer together than ordinary paragraphs.
		`<w:style w:type="paragraph" w:styleId="`, model.StyleListParagraph, `"><w:name w:val="List Paragraph"/>`,
		`<w:basedOn w:val="Normal"/><w:uiPriority w:val="34"/><w:qFormat/>`,
		`<w:pPr><w:contextualSpacing/></w:pPr></w:style>`,

		// The term of a definition list.
		`<w:style w:type="paragraph" w:styleId="`, model.StyleDefinitionTerm, `"><w:name w:val="Definition Term"/>`,
		`<w:basedOn w:val="Normal"/><w:next w:val="Normal"/>`,
		`<w:pPr><w:keepNext/><w:spacing w:after="0"/></w:pPr><w:rPr><w:b/><w:bCs/></w:rPr></w:style>`,

		// Inline code.
		`<w:style w:type="character" w:styleId="`, model.StyleVerbatimChar, `"><w:name w:val="Verbatim Char"/>`,
		`<w:rPr><w:rFonts w:ascii="`, model.MonoFont, `" w:hAnsi="`, model.MonoFont, `" w:eastAsia="`, model.MonoFont, `" w:cs="`, model.MonoFont, `"/>`,
		`<w:noProof/><w:sz w:val="`, code, `"/><w:szCs w:val="`, code, `"/></w:rPr></w:style>`,

		// Links.
		`<w:style w:type="character" w:styleId="`, model.StyleHyperlink, `"><w:name w:val="Hyperlink"/>`,
		`<w:uiPriority w:val="99"/><w:unhideWhenUsed/>`,
		`<w:rPr><w:color w:val="0563C1"/><w:u w:val="single"/></w:rPr></w:style>`,

		// Tables. The plain style only tightens paragraph spacing inside
		// cells; the grid style adds borders.
		`<w:style w:type="table" w:styleId="`, model.StyleTablePlain, `"><w:name w:val="Table Plain"/>`,
		`<w:basedOn w:val="TableNormal"/><w:uiPriority w:val="40"/>`,
		`<w:pPr><w:spacing w:after="0" w:line="240" w:lineRule="auto"/></w:pPr>`,
		`<w:tblPr><w:tblCellMar>`,
		`<w:top w:w="40" w:type="dxa"/><w:left w:w="108" w:type="dxa"/><w:bottom w:w="40" w:type="dxa"/><w:right w:w="108" w:type="dxa"/>`,
		`</w:tblCellMar></w:tblPr></w:style>`,

		`<w:style w:type="table" w:styleId="`, model.StyleTableGrid, `"><w:name w:val="Table Grid"/>`,
		`<w:basedOn w:val="`, model.StyleTablePlain, `"/><w:uiPriority w:val="39"/>`,
		`<w:tblPr><w:tblBorders>`,
		`<w:top w:val="single" w:sz="4" w:space="0" w:color="A6A6A6"/>`,
		`<w:left w:val="single" w:sz="4" w:space="0" w:color="A6A6A6"/>`,
		`<w:bottom w:val="single" w:sz="4" w:space="0" w:color="A6A6A6"/>`,
		`<w:right w:val="single" w:sz="4" w:space="0" w:color="A6A6A6"/>`,
		`<w:insideH w:val="single" w:sz="4" w:space="0" w:color="A6A6A6"/>`,
		`<w:insideV w:val="single" w:sz="4" w:space="0" w:color="A6A6A6"/>`,
		`</w:tblBorders></w:tblPr></w:style>`,
	)
	if tocLevels(doc) > 0 {
		tocStylesXML(&b)
	}
	if len(doc.Footnotes) > 0 {
		footnoteStylesXML(&b, caption)
	}
	b.s(`</w:styles>`)
	return b.Bytes()
}
