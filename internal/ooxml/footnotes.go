package ooxml

import "github.com/gomcpgo/htmltodocx/internal/model"

// Footnotes live in word/footnotes.xml, with their own relationships for
// links and images. Word needs two special footnotes before the real ones:
// the separator line above the notes on a page and the longer one used when
// a note continues on the next page. They have ids -1 and 0, which is what
// Word itself uses, and settings.xml names them.

const relFootnotes = "http://schemas.openxmlformats.org/officeDocument/2006/relationships/footnotes"

// footnoteMark writes the footnote's own number at the start of its text,
// followed by a space.
func (d *docWriter) footnoteMark() {
	d.b.s(`<w:r><w:rPr><w:rStyle w:val="`, d.sid(model.StyleFootnoteRef), `"/></w:rPr><w:footnoteRef/></w:r>`,
		`<w:r><w:t xml:space="preserve"> </w:t></w:r>`)
}

// footnotes writes word/footnotes.xml.
func (d *docWriter) footnotes(notes []*model.Footnote) {
	b := &d.b
	b.s(xmlHeader, `<w:footnotes xmlns:w="`, nsW, `" xmlns:r="`, nsR, `" xmlns:wp="`, nsWP,
		`" xmlns:a="`, nsA, `" xmlns:pic="`, nsPic, `">`,
		`<w:footnote w:type="separator" w:id="-1"><w:p><w:pPr><w:spacing w:after="0" w:line="240" w:lineRule="auto"/></w:pPr>`,
		`<w:r><w:separator/></w:r></w:p></w:footnote>`,
		`<w:footnote w:type="continuationSeparator" w:id="0"><w:p><w:pPr><w:spacing w:after="0" w:line="240" w:lineRule="auto"/></w:pPr>`,
		`<w:r><w:continuationSeparator/></w:r></w:p></w:footnote>`)
	for _, n := range notes {
		b.s(`<w:footnote w:id="`)
		b.i(n.ID)
		b.s(`">`)
		// The mark goes at the start of the first paragraph; if the note
		// starts with something else, such as a table, it gets a paragraph
		// of its own.
		if p, ok := firstBlock(n.Blocks).(*model.Paragraph); ok && !p.Props.Spacer {
			d.noteMark = true
		} else {
			b.s(`<w:p><w:pPr><w:pStyle w:val="`, d.sid(model.StyleFootnoteText), `"/></w:pPr>`)
			d.footnoteMark()
			b.s(`</w:p>`)
		}
		// Like a cell, a footnote has to end with a paragraph.
		if len(n.Blocks) > 0 {
			d.blocks(n.Blocks, true)
		}
		d.noteMark = false
		b.s(`</w:footnote>`)
	}
	b.s(`</w:footnotes>`)
}

func firstBlock(blocks []model.Block) model.Block {
	if len(blocks) == 0 {
		return nil
	}
	return blocks[0]
}

// footnoteStylesXML defines the styles of footnote text and of the number
// that refers to a footnote.
func footnoteStylesXML(b *buf, sizeHalfPt string) {
	b.s(`<w:style w:type="paragraph" w:styleId="`, model.StyleFootnoteText, `"><w:name w:val="footnote text"/>`,
		`<w:basedOn w:val="Normal"/><w:uiPriority w:val="99"/><w:unhideWhenUsed/>`,
		`<w:pPr><w:spacing w:after="0" w:line="240" w:lineRule="auto"/></w:pPr>`,
		`<w:rPr><w:sz w:val="`, sizeHalfPt, `"/><w:szCs w:val="`, sizeHalfPt, `"/></w:rPr></w:style>`,
		`<w:style w:type="character" w:styleId="`, model.StyleFootnoteRef, `"><w:name w:val="footnote reference"/>`,
		`<w:uiPriority w:val="99"/><w:unhideWhenUsed/><w:rPr><w:vertAlign w:val="superscript"/></w:rPr></w:style>`)
}
