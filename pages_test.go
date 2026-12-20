package htmltodocx

import (
	"regexp"
	"strings"
	"testing"
)

const pagesCSS = `<style>@page { size: A4; margin: 1in } @page wide { size: A4 landscape; margin: 0.5in } .wide { page: wide }</style>`

// sections returns the properties of each section of a document, in order.
func sections(doc string) []string {
	return regexp.MustCompile(`<w:sectPr>.*?</w:sectPr>`).FindAllString(doc, -1)
}

func TestNamedPages(t *testing.T) {
	const a4 = `<w:pgSz w:w="11906" w:h="16838"/>`
	const a4Land = `<w:pgSz w:w="16838" w:h="11906" w:orient="landscape"/><w:pgMar w:top="720" w:right="720" w:bottom="720" w:left="720"`
	tests := []struct {
		name string
		html string
		want []string // a part of each section's properties
	}{
		{"a landscape section between portrait ones",
			`<p>a</p><section class="wide"><p>b</p></section><p>c</p>`, []string{a4, a4Land, a4}},
		{"named at the start", `<section class="wide"><p>a</p></section><p>b</p>`, []string{a4Land, a4}},
		{"two named pages in a row",
			`<style>@page tall { size: A5 } .tall { page: tall }</style><p>a</p><div class="wide"><p>b</p></div><div class="tall"><p>c</p></div>`,
			[]string{a4, a4Land, `<w:pgSz w:w="8391" w:h="11906"/><w:pgMar w:top="1440"`}},
		{"a name with no rule", `<p>a</p><div style="page: other"><p>b</p></div>`, []string{a4, a4}},
		{"a change inside a table is ignored", `<table><tr><td><p class="wide">a</p></td></tr></table>`, []string{a4}},
		{"the same page goes on", `<section class="wide"><p>a</p></section><section class="wide"><p>b</p></section>`, []string{a4Land}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			parts := convert(t, pagesCSS+tt.html, nil)
			checkPackage(t, parts)
			got := sections(string(parts["word/document.xml"]))
			if len(got) != len(tt.want) {
				t.Fatalf("%d sections, want %d:\n%s", len(got), len(tt.want), strings.Join(got, "\n"))
			}
			for i, w := range tt.want {
				if !strings.Contains(got[i], w) {
					t.Errorf("section %d: want %s in\n%s", i+1, w, got[i])
				}
			}
		})
	}
}

func TestNamedPageEnds(t *testing.T) {
	doc := string(convert(t, pagesCSS+`<p>a</p><section class="wide"><table style="width: 100%"><tr><td>b</td></tr></table></section><p>c</p>`, nil)["word/document.xml"])
	// The portrait section ends with its last paragraph, and the landscape
	// one with a paragraph added after its table.
	wantInOrder(t, doc, []string{`<w:sectPr>`, `>a<`, `</w:tbl><w:p><w:pPr><w:spacing w:before="0" w:after="0" w:line="20" w:lineRule="exact"/>`,
		`<w:sectPr>`, `>c<`, `<w:sectPr>`}, nil)
	// The table is as wide as the text of a landscape page.
	if !strings.Contains(doc, `<w:tblW w:w="15398" w:type="dxa"/>`) {
		t.Errorf("the table does not fill the landscape page:\n%s", doc)
	}
}

func TestNamedPageWarnings(t *testing.T) {
	var got []string
	opts := &Options{Warn: func(w Warning) { got = append(got, w.String()) }}
	convert(t, pagesCSS+`<ul><li><p class="wide">a</p></li></ul>`, opts)
	if !strings.Contains(strings.Join(got, "\n"), "page: a named page inside a table, a list or a box was ignored") {
		t.Errorf("no warning:\n%s", strings.Join(got, "\n"))
	}
}

// headerParts returns the headers and footers of a document by their type in
// each section, as "section type kind: text".
func headerParts(t *testing.T, parts map[string][]byte) []string {
	t.Helper()
	doc := string(parts["word/document.xml"])
	rels := string(parts["word/_rels/document.xml.rels"])
	text := regexp.MustCompile(`<w:t(?: [^>]*)?>([^<]*)</w:t>`)
	var out []string
	for i, s := range sections(doc) {
		for _, m := range regexp.MustCompile(`<w:(header|footer)Reference w:type="(\w+)" r:id="(\w+)"/>`).FindAllStringSubmatch(s, -1) {
			target := regexp.MustCompile(`Id="` + m[3] + `" Type="[^"]*" Target="([^"]*)"`).FindStringSubmatch(rels)
			if target == nil {
				t.Fatalf("no relationship %s", m[3])
			}
			var words []string
			for _, w := range text.FindAllStringSubmatch(string(parts["word/"+target[1]]), -1) {
				words = append(words, w[1])
			}
			out = append(out, string(rune('1'+i))+" "+m[2]+" "+m[1]+": "+strings.Join(words, ""))
		}
	}
	return out
}

func TestHeadersAndFooters(t *testing.T) {
	tests := []struct {
		name        string
		html        string
		want        []string
		first, even bool // whether the document sets these pages apart
	}{
		{"header and footer",
			`<header hidden><p>Report</p></header><footer hidden><p>Page <span data-field="page">1</span> of <span data-field="pages">2</span></p></footer><p>a</p>`,
			[]string{"1 default header: Report", "1 default footer: Page 1 of 2"}, false, false},
		{"an empty first page",
			`<header hidden><p>Report</p></header><header data-page="first" hidden></header><footer hidden><p>f</p></footer><p>a</p>`,
			[]string{"1 default header: Report", "1 first header: ", "1 default footer: f", "1 first footer: f"}, true, false},
		{"even pages",
			`<header hidden><p>odd</p></header><header data-page="even" hidden><p>even</p></header><footer hidden><p>f</p></footer><p>a</p>`,
			[]string{"1 default header: odd", "1 even header: even", "1 default footer: f", "1 even footer: f"}, false, true},
		{"a later one of a kind wins",
			`<header hidden><p>a</p></header><header hidden><p>b</p></header><p>c</p>`, []string{"1 default header: b"}, false, false},
		{"not hidden, in the text", `<header><p>a</p></header><p>b</p>`, nil, false, false},
		{"hidden elsewhere", `<div><header hidden><p>a</p></header></div><p>b</p>`, nil, false, false},
		{"a section with its own",
			pagesCSS + `<header hidden><p>doc</p></header><header data-page="first" hidden></header><footer hidden><p>f</p></footer>` +
				`<p>a</p><section class="wide"><header hidden><p>wide</p></header><p>b</p></section><p>c</p>`,
			[]string{"1 default header: doc", "1 first header: ", "1 default footer: f", "1 first footer: f",
				"2 default header: wide", "2 default footer: f", "3 default header: doc", "3 default footer: f"}, true, false},
		{"a section without its own, of another width", pagesCSS + `<header hidden><p>doc</p></header><p>a</p><section class="wide"><p>b</p></section><p>c</p>`,
			[]string{"1 default header: doc", "2 default header: doc", "3 default header: doc"}, false, false},
		{"a section without its own, of the same width", `<header hidden><p>doc</p></header><p>a</p><section style="page: x"><p>b</p></section><p>c</p>`,
			[]string{"1 default header: doc"}, false, false},
		{"a section with its own and none in the document",
			pagesCSS + `<p>a</p><section class="wide"><footer hidden><p>wide</p></footer><p>b</p></section><p>c</p>`,
			[]string{"2 default footer: wide", "3 default footer: "}, false, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			parts := convert(t, tt.html, nil)
			checkPackage(t, parts)
			if got := headerParts(t, parts); strings.Join(got, "\n") != strings.Join(tt.want, "\n") {
				t.Errorf("got\n%s\nwant\n%s", strings.Join(got, "\n"), strings.Join(tt.want, "\n"))
			}
			doc := string(parts["word/document.xml"])
			if strings.Count(doc, "<w:titlePg/>") != map[bool]int{true: 1}[tt.first] {
				t.Errorf("titlePg: want it on the first section only, %v, in\n%s", tt.first, doc)
			}
			if strings.Contains(string(parts["word/settings.xml"]), "<w:evenAndOddHeaders/>") != tt.even {
				t.Errorf("evenAndOddHeaders: want %v", tt.even)
			}
		})
	}
}

func TestHeaderContent(t *testing.T) {
	parts := convert(t, `<style>@page { --header-distance: 1cm; --footer-distance: 0.5in }</style>`+
		`<header hidden><table><tr><td><img src="`+pngDataURI+`" alt="Logo"></td><td><a href="https://example.com/">site</a></td></tr></table></header>`+
		`<p>Page <strong><span data-field="page">3</span></strong></p>`, nil)
	checkPackage(t, parts)
	hdr := string(parts["word/header1.xml"])
	// A table ends with a paragraph, and the picture and link are
	// relationships of the header.
	wantInOrder(t, hdr, []string{`<w:hdr `, `<w:tbl>`, `<a:blip r:embed="rId1"`, `<w:hyperlink r:id="rId2"`, `</w:tbl><w:p>`, `</w:hdr>`}, nil)
	rels := string(parts["word/_rels/header1.xml.rels"])
	wantInOrder(t, rels, []string{`Id="rId1"`, `Target="media/image1.png"`, `Id="rId2"`, `Target="https://example.com/"`}, nil)
	if !strings.Contains(string(parts["[Content_Types].xml"]), `<Override PartName="/word/header1.xml" ContentType="application/vnd.openxmlformats-officedocument.wordprocessingml.header+xml"/>`) {
		t.Error("the header has no content type")
	}
	doc := string(parts["word/document.xml"])
	const bold = `<w:r><w:rPr><w:b/><w:bCs/></w:rPr>`
	wantInOrder(t, doc, []string{bold + `<w:fldChar w:fldCharType="begin"/></w:r>`, bold + `<w:instrText xml:space="preserve"> PAGE </w:instrText></w:r>`,
		bold + `<w:fldChar w:fldCharType="separate"/></w:r>`, bold + `<w:t>3</w:t></w:r>`, bold + `<w:fldChar w:fldCharType="end"/></w:r>`,
		`w:header="567" w:footer="720"`}, nil)
}

func TestHeadersReplaceReference(t *testing.T) {
	parts := convert(t, `<footer hidden><p>Ours</p></footer><p>a</p>`, &Options{Reference: refDocx(t)})
	checkPackage(t, parts)
	if got := headerParts(t, parts); strings.Join(got, "\n") != "1 default footer: Ours" {
		t.Errorf("got\n%s", strings.Join(got, "\n"))
	}
	doc := string(parts["word/document.xml"])
	if strings.Contains(doc, "<w:titlePg/>") || strings.Contains(string(parts["word/settings.xml"]), "evenAndOddHeaders") {
		t.Errorf("the reference's first and even pages are kept:\n%s", doc)
	}
	// The reference still gives the distances.
	if !strings.Contains(doc, `w:header="500" w:footer="400"`) {
		t.Errorf("the reference's distances are lost:\n%s", doc)
	}
}

func TestHeaderWidthOfItsSection(t *testing.T) {
	parts := convert(t, pagesCSS+`<header hidden><table style="width: 100%"><tr><td>a</td></tr></table></header>`+
		`<p>b</p><section class="wide"><p>c</p></section>`, nil)
	checkPackage(t, parts)
	for name, want := range map[string]string{"header1.xml": `<w:tblW w:w="9026" w:type="dxa"/>`, "header2.xml": `<w:tblW w:w="15398" w:type="dxa"/>`} {
		if !strings.Contains(string(parts["word/"+name]), want) {
			t.Errorf("%s: want %s in\n%s", name, want, parts["word/"+name])
		}
	}
}
