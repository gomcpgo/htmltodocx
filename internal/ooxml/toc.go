package ooxml

import (
	"strconv"
	"strings"

	"github.com/gomcpgo/htmltodocx/internal/model"
)

// A table of contents is a TOC field. Word fills it in when the field is
// updated; until then readers show the field's cached result, which is
// written here: one entry per heading, linking to a bookmark on the heading.
// There are no page numbers, since the converter does no page layout.

// tocEntry is a heading listed in a table of contents.
type tocEntry struct {
	level    int
	text     string
	bookmark string
}

// maxTOCEntries bounds the cached entries; Word rebuilds the full list when
// the field is updated.
const maxTOCEntries = 5000

// headingLevel returns the outline level of a paragraph with a heading
// style, or 0.
func headingLevel(p *model.Paragraph) int {
	s, ok := strings.CutPrefix(p.Props.Style, model.StyleHeadingPrefix)
	if !ok {
		return 0
	}
	n, err := strconv.Atoi(s)
	if err != nil || n < 1 || n > 9 {
		return 0
	}
	return n
}

// tocLevels returns the most heading levels any table of contents in the
// document lists, or 0 if it has none.
func tocLevels(doc *model.Document) int {
	levels := 0
	var find func([]model.Block)
	find = func(blocks []model.Block) {
		for _, blk := range blocks {
			switch v := blk.(type) {
			case *model.TOC:
				levels = max(levels, min(max(v.Levels, 1), 9))
			case *model.Table:
				for _, r := range v.Rows {
					for _, c := range r.Cells {
						find(c.Blocks)
					}
				}
			}
		}
	}
	find(doc.Blocks)
	return levels
}

// planTOC finds the headings that the document's tables of contents list,
// in document order, and names a bookmark for each.
func planTOC(doc *model.Document) (map[*model.Paragraph]*tocEntry, []*tocEntry) {
	levels := tocLevels(doc)
	if levels == 0 {
		return nil, nil
	}
	entries := map[*model.Paragraph]*tocEntry{}
	var order []*tocEntry
	var walk func([]model.Block)
	walk = func(blocks []model.Block) {
		for _, blk := range blocks {
			if len(entries) >= maxTOCEntries {
				return
			}
			switch v := blk.(type) {
			case *model.Paragraph:
				lvl := headingLevel(v)
				if lvl == 0 || lvl > levels {
					continue
				}
				text := strings.Join(strings.Fields(plainText(v.Inlines)), " ")
				if text == "" {
					continue
				}
				if v.Props.Num != nil && v.Props.Num.Label != "" {
					text = v.Props.Num.Label + " " + text
				}
				e := &tocEntry{level: lvl, text: text, bookmark: "_Toc" + strconv.Itoa(len(order)+1)}
				entries[v] = e
				order = append(order, e)
			case *model.Table:
				for _, r := range v.Rows {
					for _, c := range r.Cells {
						walk(c.Blocks)
					}
				}
			}
		}
	}
	walk(doc.Blocks)
	return entries, order
}

// plainText returns the text of inlines, without formatting.
func plainText(ins []model.Inline) string {
	var sb strings.Builder
	var walk func([]model.Inline)
	walk = func(ins []model.Inline) {
		for _, in := range ins {
			switch v := in.(type) {
			case *model.Text:
				sb.WriteString(v.Text)
			case *model.LineBreak:
				sb.WriteByte(' ')
			case *model.Link:
				walk(v.Inlines)
			}
		}
	}
	walk(ins)
	return sb.String()
}

// toc writes a table of contents: the field and its cached result.
func (d *docWriter) toc(t *model.TOC) {
	b := &d.b
	levels := min(max(t.Levels, 1), 9)
	var list []*tocEntry
	for _, e := range d.tocOrder {
		if e.level <= levels {
			list = append(list, e)
		}
	}
	begin := func() {
		b.s(`<w:r><w:fldChar w:fldCharType="begin"/></w:r>`,
			`<w:r><w:instrText xml:space="preserve"> TOC \o "1-`, strconv.Itoa(levels), `" \h \z \u </w:instrText></w:r>`,
			`<w:r><w:fldChar w:fldCharType="separate"/></w:r>`)
	}
	const end = `<w:r><w:fldChar w:fldCharType="end"/></w:r>`
	if len(list) == 0 {
		b.s(`<w:p>`)
		begin()
		b.s(end, `</w:p>`)
		return
	}
	for i, e := range list {
		b.s(`<w:p><w:pPr><w:pStyle w:val="`, d.sid(tocStyle(e.level)), `"/></w:pPr>`)
		if i == 0 {
			begin()
		}
		b.s(`<w:hyperlink w:anchor="`, e.bookmark, `" w:history="1"><w:r>`)
		d.runText(e.text)
		b.s(`</w:r></w:hyperlink>`)
		if i == len(list)-1 {
			b.s(end)
		}
		b.s(`</w:p>`)
	}
}

func tocStyle(level int) string { return "TOC" + strconv.Itoa(level) }

// tocStylesXML defines the styles of table of contents entries, TOC 1 to
// TOC 9, each indented one step more than the last.
func tocStylesXML(b *buf) {
	for lvl := 1; lvl <= 9; lvl++ {
		n := strconv.Itoa(lvl)
		b.s(`<w:style w:type="paragraph" w:styleId="TOC`, n, `"><w:name w:val="toc `, n, `"/>`,
			`<w:basedOn w:val="Normal"/><w:next w:val="Normal"/><w:uiPriority w:val="39"/><w:unhideWhenUsed/>`,
			`<w:pPr><w:spacing w:after="100"/>`)
		if lvl > 1 {
			b.s(`<w:ind w:left="`, strconv.Itoa((lvl-1)*220), `"/>`)
		}
		b.s(`</w:pPr></w:style>`)
	}
}
