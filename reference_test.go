package htmltodocx

import (
	"archive/zip"
	"bytes"
	"encoding/base64"
	"errors"
	"strings"
	"testing"
)

// Reference documents for the tests are built here, from ECMA-376, never
// saved from Word.

const (
	refNS  = `xmlns:w="http://schemas.openxmlformats.org/wordprocessingml/2006/main" xmlns:r="http://schemas.openxmlformats.org/officeDocument/2006/relationships"`
	relPfx = "http://schemas.openxmlformats.org/officeDocument/2006/relationships/"
)

// zipParts builds a zip file from names and contents, in order.
func zipParts(t testing.TB, parts ...string) []byte {
	t.Helper()
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	for i := 0; i+1 < len(parts); i += 2 {
		w, err := zw.Create(parts[i])
		if err != nil {
			t.Fatal(err)
		}
		if _, err := w.Write([]byte(parts[i+1])); err != nil {
			t.Fatal(err)
		}
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func rels(pairs ...string) string {
	var b strings.Builder
	b.WriteString(`<?xml version="1.0"?><Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships">`)
	for i := 0; i+2 < len(pairs); i += 3 {
		b.WriteString(`<Relationship Id="` + pairs[i] + `" Type="` + relPfx + pairs[i+1] + `" Target="` + pairs[i+2] + `"/>`)
	}
	b.WriteString(`</Relationships>`)
	return b.String()
}

func refPNG(t testing.TB) string {
	data, err := base64.StdEncoding.DecodeString(strings.TrimPrefix(pngDataURI, "data:image/png;base64,"))
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

const refStyles = `<?xml version="1.0"?><w:styles ` + refNS + `>
<w:docDefaults><w:rPrDefault><w:rPr><w:rFonts w:ascii="Brand Sans" w:hAnsi="Brand Sans"/></w:rPr></w:rPrDefault></w:docDefaults>
<w:style w:type="paragraph" w:default="1" w:styleId="Normal"><w:name w:val="Normal"/></w:style>
<w:style w:type="paragraph" w:styleId="berschrift1"><w:name w:val="heading 1"/><w:basedOn w:val="Normal"/>
<w:pPr><w:numPr><w:numId w:val="5"/></w:numPr><w:outlineLvl w:val="0"/></w:pPr><w:rPr><w:color w:val="C00000"/></w:rPr></w:style>
<w:style w:type="character" w:styleId="Link"><w:name w:val="Hyperlink"/><w:rPr><w:color w:val="00A0A0"/></w:rPr></w:style>
<w:style w:type="paragraph" w:styleId="Quote"><w:name w:val="Custom Quote"/></w:style>
<w:style w:type="paragraph" w:styleId="Header"><w:name w:val="header"/></w:style>
</w:styles>`

const refNumbering = `<?xml version="1.0"?><w:numbering ` + refNS + `>
<w:abstractNum w:abstractNumId="3"><w:lvl w:ilvl="0"><w:start w:val="1"/><w:numFmt w:val="decimal"/><w:lvlText w:val="%1."/></w:lvl></w:abstractNum>
<w:num w:numId="5"><w:abstractNumId w:val="3"/></w:num></w:numbering>`

// refDocx builds a reference document with styles, lists, a theme, a font
// table, settings, a header with a logo and a first-page footer. extra
// parts are added after them, and replace the defaults by name.
func refDocx(t testing.TB, extra ...string) []byte {
	t.Helper()
	parts := []string{
		"[Content_Types].xml", `<?xml version="1.0"?><Types xmlns="http://schemas.openxmlformats.org/package/2006/content-types"/>`,
		"_rels/.rels", rels("rId1", "officeDocument", "word/document.xml"),
		"word/document.xml", `<?xml version="1.0"?><w:document ` + refNS + `><w:body><w:p><w:r><w:t>Template text</w:t></w:r></w:p>
<w:sectPr><w:headerReference w:type="default" r:id="rId10"/><w:footerReference w:type="first" r:id="rId11"/>
<w:pgSz w:w="12240" w:h="15840"/><w:pgMar w:top="1080" w:right="1080" w:bottom="1080" w:left="1080" w:header="500" w:footer="400" w:gutter="0"/>
<w:titlePg/></w:sectPr></w:body></w:document>`,
		"word/_rels/document.xml.rels", rels(
			"rId1", "styles", "styles.xml", "rId2", "numbering", "numbering.xml", "rId3", "theme", "theme/theme1.xml",
			"rId4", "fontTable", "fontTable.xml", "rId5", "settings", "settings.xml",
			"rId10", "header", "header1.xml", "rId11", "footer", "footer1.xml"),
		"word/styles.xml", refStyles,
		"word/numbering.xml", refNumbering,
		"word/theme/theme1.xml", `<?xml version="1.0"?><a:theme xmlns:a="http://schemas.openxmlformats.org/drawingml/2006/main" name="Brand"/>`,
		"word/fontTable.xml", `<?xml version="1.0"?><w:fonts ` + refNS + `><w:font w:name="Brand Sans"/></w:fonts>`,
		"word/settings.xml", `<?xml version="1.0"?><w:settings ` + refNS + `><w:evenAndOddHeaders/></w:settings>`,
		"word/header1.xml", `<?xml version="1.0"?><w:hdr ` + refNS + ` xmlns:wp="http://schemas.openxmlformats.org/drawingml/2006/wordprocessingDrawing"><w:p><w:pPr><w:pStyle w:val="Header"/></w:pPr>` +
			`<w:r><w:t>Brand Header</w:t></w:r><w:r><w:drawing><wp:inline><wp:docPr id="7" name="Logo"/></wp:inline></w:drawing></w:r></w:p></w:hdr>`,
		"word/_rels/header1.xml.rels", rels("rId1", "image", "media/logo.png"),
		"word/media/logo.png", refPNG(t),
		"word/footer1.xml", `<?xml version="1.0"?><w:ftr ` + refNS + `><w:p><w:r><w:fldChar w:fldCharType="begin"/></w:r><w:r><w:instrText> PAGE </w:instrText></w:r><w:r><w:fldChar w:fldCharType="end"/></w:r></w:p></w:ftr>`,
	}
	for i := 0; i+1 < len(extra); i += 2 {
		replaced := false
		for j := 0; j+1 < len(parts); j += 2 {
			if parts[j] == extra[i] {
				parts[j+1], replaced = extra[i+1], true
			}
		}
		if !replaced {
			parts = append(parts, extra[i], extra[i+1])
		}
	}
	return zipParts(t, parts...)
}

const refHTML = `<style>body { font-family: Georgia; color: #333333 } @page { size: a5; margin: 2in }</style>
<h1>Title</h1><p>See <a href="https://example.com/">this</a>.</p><blockquote>Quoted</blockquote>
<ul><li>one</li></ul><pre><code>x := 1</code></pre><p><img src="` + pngDataURI + `" alt="dot"></p>`

func TestReference(t *testing.T) {
	var warnings []string
	parts := convert(t, refHTML, &Options{Reference: refDocx(t), Warn: func(w Warning) { warnings = append(warnings, w.String()) }})
	checkPackage(t, parts)
	doc := string(parts["word/document.xml"])
	styles := string(parts["word/styles.xml"])
	numbering := string(parts["word/numbering.xml"])

	wantInOrder(t, doc, []string{
		`<w:pStyle w:val="berschrift1"/>`, `>Title<`, // heading 1 by name, under its localized id
		`<w:rStyle w:val="Link"/>`, `>this<`, // the reference's Hyperlink
		`<w:pStyle w:val="Quote_2"/>`, `>Quoted<`, // ours, renamed: the reference's "Quote" is another style
		`<w:numId w:val="6"/>`, // our list, numbered after the reference's
		`<wp:docPr id="8"`,     // after the header's drawing
		`<w:sectPr><w:headerReference w:type="default" r:id="rId`, `<w:footerReference w:type="first" r:id="rId`,
		`<w:pgSz w:w="12240" w:h="15840"/><w:pgMar w:top="1080" w:right="1080" w:bottom="1080" w:left="1080" w:header="500" w:footer="400" w:gutter="0"/><w:titlePg/></w:sectPr>`,
	}, []string{`Template text`, `Heading1`})

	wantInOrder(t, styles, []string{`Brand Sans`, `w:styleId="berschrift1"`, `w:styleId="Quote"><w:name w:val="Custom Quote"/>`,
		`w:styleId="Quote_2"><w:name w:val="Quote"/>`, `w:styleId="SourceCode"`},
		[]string{`Georgia`, `w:styleId="Heading1"`, `w:styleId="Hyperlink"`, `w:styleId="Normal" w:default="1"`, `w:default="1" w:styleId="Normal"><w:name w:val="Normal"/><w:qFormat/>`})
	if strings.Count(styles, `w:type="paragraph" w:default="1"`) != 1 {
		t.Errorf("one default paragraph style expected:\n%s", styles)
	}
	wantInOrder(t, numbering, []string{`w:abstractNumId="3"`, `<w:abstractNum w:abstractNumId="4">`, `<w:num w:numId="5">`, `<w:num w:numId="6"><w:abstractNumId w:val="4"/>`}, nil)

	for _, name := range []string{"word/theme/theme1.xml", "word/fontTable.xml", "word/header1.xml", "word/footer2.xml", "word/media/ref1.png"} {
		if _, ok := parts[name]; !ok {
			t.Errorf("missing %s", name)
		}
	}
	if !strings.Contains(string(parts["word/header1.xml"]), "Brand Header") {
		t.Error("header text was not copied")
	}
	if got := string(parts["word/_rels/header1.xml.rels"]); !strings.Contains(got, `Target="media/ref1.png"`) {
		t.Errorf("header rels: %s", got)
	}
	ct := string(parts["[Content_Types].xml"])
	for _, want := range []string{`PartName="/word/header1.xml"`, `PartName="/word/footer2.xml"`, `PartName="/word/theme/theme1.xml"`, `PartName="/word/fontTable.xml"`, `Extension="png"`} {
		if !strings.Contains(ct, want) {
			t.Errorf("content types lack %s", want)
		}
	}
	// Even pages have no header of their own here, so the setting is not
	// carried over.
	if strings.Contains(string(parts["word/settings.xml"]), `evenAndOddHeaders`) {
		t.Error("evenAndOddHeaders without an even header")
	}
	if len(warnings) != 0 {
		t.Errorf("unexpected warnings: %v", warnings)
	}
}

func TestReferencePageSetup(t *testing.T) {
	ref := refDocx(t)
	// The reference wins over @page.
	if got := sectPr(t, `<style>@page { size: a5; margin: 2in }</style>x`, &Options{Reference: ref}); !strings.Contains(got, `<w:pgSz w:w="12240" w:h="15840"/><w:pgMar w:top="1080"`) {
		t.Errorf("reference page setup should win over @page: %s", got)
	}
	// Options win over the reference.
	got := sectPr(t, `x`, &Options{Reference: ref, Page: Page{Size: A4, Landscape: true, Margins: Margins{720, 720, 720, 720}}})
	if !strings.Contains(got, `<w:pgSz w:w="16838" w:h="11906" w:orient="landscape"/><w:pgMar w:top="720" w:right="720" w:bottom="720" w:left="720" w:header="500"`) {
		t.Errorf("options should win over the reference: %s", got)
	}
	// Without a page size the reference's margins still apply.
	noSize := refDocx(t, "word/document.xml", `<?xml version="1.0"?><w:document `+refNS+`><w:body><w:sectPr><w:pgMar w:top="100" w:right="200" w:bottom="300" w:left="400" w:header="10" w:footer="20" w:gutter="0"/></w:sectPr></w:body></w:document>`)
	if got := sectPr(t, `<style>@page { size: letter }</style>x`, &Options{Reference: noSize}); !strings.Contains(got, `<w:pgSz w:w="12240" w:h="15840"/><w:pgMar w:top="100" w:right="200" w:bottom="300" w:left="400" w:header="10" w:footer="20"`) {
		t.Errorf("@page size with the reference's margins: %s", got)
	}
}

func TestReferenceEvenHeaders(t *testing.T) {
	ref := refDocx(t,
		"word/document.xml", `<?xml version="1.0"?><w:document `+refNS+`><w:body><w:sectPr><w:headerReference w:type="even" r:id="rId10"/></w:sectPr></w:body></w:document>`)
	parts := convert(t, `x`, &Options{Reference: ref})
	checkPackage(t, parts)
	if !strings.Contains(string(parts["word/settings.xml"]), `<w:defaultTabStop w:val="720"/><w:evenAndOddHeaders/><w:characterSpacingControl`) {
		t.Errorf("settings: %s", parts["word/settings.xml"])
	}
	if strings.Contains(string(parts["word/document.xml"]), `<w:titlePg/>`) {
		t.Error("titlePg without the reference asking for it")
	}
}

// A part that relates to something that is not copied is left out, with a
// warning, rather than copied with a dangling relationship.
func TestReferenceDropsParts(t *testing.T) {
	ref := refDocx(t, "word/_rels/header1.xml.rels", rels("rId1", "chart", "charts/chart1.xml"))
	var warnings []string
	parts := convert(t, `x`, &Options{Reference: ref, Warn: func(w Warning) { warnings = append(warnings, w.String()) }})
	checkPackage(t, parts)
	if _, ok := parts["word/header1.xml"]; ok {
		t.Error("header with a chart was copied")
	}
	if !strings.Contains(strings.Join(warnings, "\n"), "reference: word/header1.xml was left out") {
		t.Errorf("warnings: %v", warnings)
	}
	if doc := string(parts["word/document.xml"]); strings.Contains(doc, `w:type="default"`) || !strings.Contains(doc, `<w:footerReference w:type="first"`) {
		t.Errorf("only the footer should be referenced: %s", doc[strings.Index(doc, "<w:sectPr>"):])
	}
}

func TestReferenceErrors(t *testing.T) {
	bomb := func() []byte {
		var buf bytes.Buffer
		zw := zip.NewWriter(&buf)
		w, _ := zw.Create("_rels/.rels")
		w.Write([]byte(rels("rId1", "officeDocument", "word/document.xml")))
		w, _ = zw.Create("word/document.xml")
		zeros := make([]byte, 1<<20)
		for range 20 {
			w.Write(zeros)
		}
		zw.Close()
		return buf.Bytes()
	}()
	many := func() []byte {
		var parts []string
		for i := range 5000 {
			parts = append(parts, "f"+strings.Repeat("x", i%7)+string(rune('a'+i%26))+strings.Repeat("y", i/26), "")
		}
		return zipParts(t, parts...)
	}()
	tests := map[string][]byte{
		"not a zip":     []byte("hello"),
		"no main part":  zipParts(t, "_rels/.rels", rels()),
		"missing main":  zipParts(t, "_rels/.rels", rels("rId1", "officeDocument", "word/document.xml")),
		"bad styles":    refDocx(t, "word/styles.xml", `<w:styles `+refNS+`><w:style>`),
		"unbound w":     refDocx(t, "word/styles.xml", `<x:styles xmlns:x="http://schemas.openxmlformats.org/wordprocessingml/2006/main"/>`),
		"empty root":    refDocx(t, "word/styles.xml", `<w:styles `+refNS+`/>`),
		"bad header":    refDocx(t, "word/header1.xml", `<w:hdr>`),
		"huge list ids": refDocx(t, "word/numbering.xml", `<w:numbering `+refNS+`><w:num w:numId="99999999999"/></w:numbering>`),
		"zip bomb":      bomb,
		"many files":    many,
	}
	for name, ref := range tests {
		t.Run(name, func(t *testing.T) {
			_, err := ConvertString(t.Context(), `<p>x</p>`, &Options{Reference: ref})
			if !errors.Is(err, ErrReference) {
				t.Errorf("want ErrReference, got %v", err)
			}
		})
	}
}

func FuzzReference(f *testing.F) {
	f.Add(refDocx(f))
	f.Add(zipParts(f, "_rels/.rels", rels("rId1", "officeDocument", "word/document.xml"), "word/document.xml", `<w:document `+refNS+`/>`))
	f.Fuzz(func(t *testing.T, ref []byte) {
		fuzzReference(t, ref)
	})
}

// FuzzReferenceParts varies the parts of a reference rather than the zip
// around them, which the fuzzer would otherwise mostly break.
func FuzzReferenceParts(f *testing.F) {
	f.Add(refStyles, refNumbering, `<w:document `+refNS+`><w:body><w:sectPr><w:headerReference w:type="default" r:id="rId10"/></w:sectPr></w:body></w:document>`)
	f.Fuzz(func(t *testing.T, styles, numbering, document string) {
		fuzzReference(t, refDocx(t, "word/styles.xml", styles, "word/numbering.xml", numbering, "word/document.xml", document))
	})
}

func fuzzReference(t *testing.T, ref []byte) {
	data, err := ConvertString(t.Context(), `<h1>T</h1><ol><li>a</li></ol><p>b<a href="#x">c</a></p><pre>d</pre>`, &Options{Reference: ref})
	if err != nil {
		if !errors.Is(err, ErrReference) {
			t.Fatalf("error not wrapping ErrReference: %v", err)
		}
		return
	}
	checkPackage(t, unzip(t, data))
}
