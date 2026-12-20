package ooxml

import (
	"strconv"

	"github.com/gomcpgo/htmltodocx/internal/model"
)

// Headers and footers of the HTML live in parts of their own, header1.xml,
// footer1.xml and so on, which the properties of their sections refer to.
// Word shows a section's default header also on its first page and on even
// pages unless it has one for them, but only where the document does not
// set those pages apart. Where it does, a section that has a default header
// and none for the first or even pages gets the default one for them too, as
// a browser shows it there.

// headerParts writes the parts of the headers and footers, and returns the
// references that the properties of each section hold.
func (d *docWriter) headerParts(doc *model.Document, evenOdd bool) (map[*model.Section]string, []part) {
	refs := map[*model.Section]string{}
	var parts []part
	count := map[bool]int{}
	for _, s := range doc.Sections {
		var b buf
		first := titlePage(s)
		for _, footer := range []bool{false, true} {
			own := map[string]*model.Header{}
			for _, h := range s.Headers {
				if h.Footer == footer {
					own[h.Type] = h
				}
			}
			if def := own["default"]; def != nil {
				if first && own["first"] == nil {
					own["first"] = def
				}
				if evenOdd && own["even"] == nil {
					own["even"] = def
				}
			}
			for _, typ := range []string{"default", "first", "even"} {
				h := own[typ]
				if h == nil {
					continue
				}
				count[footer]++
				kind, tag, rel, ct := "header", "hdr", relHeader, ctHeader
				if footer {
					kind, tag, rel, ct = "footer", "ftr", relFooter, ctFooter
				}
				name := kind + strconv.Itoa(count[footer]) + ".xml"
				hw := newDocWriter(d.pkgState)
				hw.b.s(xmlHeader, `<w:`, tag, ` xmlns:w="`, nsW, `" xmlns:r="`, nsR, `" xmlns:wp="`, nsWP,
					`" xmlns:a="`, nsA, `" xmlns:pic="`, nsPic, `">`)
				hw.blocks(h.Blocks, true)
				hw.b.s(`</w:`, tag, `>`)
				parts = append(parts, part{name: "word/" + name, data: hw.b.Bytes(), contentType: ct})
				parts = append(parts, relsPart(name, hw.rels)...)
				b.s(`<w:`, kind, `Reference w:type="`, typ, `" r:id="`, d.addRel(rel, name, false), `"/>`)
			}
		}
		refs[s] = string(b.Bytes())
	}
	return refs, parts
}

// titlePage reports whether a section sets its first page apart.
func titlePage(s *model.Section) bool {
	for _, h := range s.Headers {
		if h.Type == "first" {
			return true
		}
	}
	return false
}

// sectPr writes the properties of a section.
func (d *docWriter) sectPr(s *model.Section) {
	p := d.page
	if np, ok := d.named[s.Page]; ok && s.Page != "" {
		p = np
	}
	b := &d.b
	b.s(`<w:sectPr>`, d.headerRefs[s])
	if s == d.firstSection {
		b.s(d.sectExtra)
	}
	b.s(`<w:pgSz w:w="`)
	b.i(p.PageWidth)
	b.s(`" w:h="`)
	b.i(p.PageHeight)
	if p.Landscape {
		b.s(`" w:orient="landscape`)
	}
	b.s(`"/><w:pgMar w:top="`)
	b.i(p.MarginTop)
	b.s(`" w:right="`)
	b.i(p.MarginRight)
	b.s(`" w:bottom="`)
	b.i(p.MarginBottom)
	b.s(`" w:left="`)
	b.i(p.MarginLeft)
	b.s(`" w:header="`)
	b.i(p.HeaderDist)
	b.s(`" w:footer="`)
	b.i(p.FooterDist)
	b.s(`" w:gutter="`)
	b.i(p.Gutter)
	b.s(`"/>`)
	if titlePage(s) || d.titlePg && s == d.firstSection {
		b.s(`<w:titlePg/>`)
	}
	b.s(`</w:sectPr>`)
}
