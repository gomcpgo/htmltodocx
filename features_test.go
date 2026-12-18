package htmltodocx

import (
	"strings"
	"testing"
)

// wantInOrder fails the test unless every string in want appears in got, in
// order, and none of wantNot appears.
func wantInOrder(t *testing.T, got string, want, wantNot []string) {
	t.Helper()
	rest := got
	for _, w := range want {
		i := strings.Index(rest, w)
		if i < 0 {
			t.Errorf("missing %s (in order) in\n%s", w, got)
			return
		}
		rest = rest[i+len(w):]
	}
	for _, w := range wantNot {
		if strings.Contains(got, w) {
			t.Errorf("unexpected %s in\n%s", w, got)
		}
	}
}

func TestCellPadding(t *testing.T) {
	tests := []struct {
		name    string
		html    string
		want    []string
		wantNot []string
	}{
		{
			name: "padding shared by every cell is written once on the table",
			html: `<style>td, th { padding: 6px 12px }</style><table><tr><th>A</th><th>B</th></tr><tr><td>1</td><td>2</td></tr></table>`,
			want: []string{`<w:tblCellMar><w:top w:w="90" w:type="dxa"/><w:left w:w="180" w:type="dxa"/>` +
				`<w:bottom w:w="90" w:type="dxa"/><w:right w:w="180" w:type="dxa"/></w:tblCellMar>`},
			wantNot: []string{`<w:tcMar>`},
		},
		{
			name: "padding that differs between cells is written on each",
			html: `<table><tr><td style="padding: 10px">a</td><td>b</td></tr></table>`,
			want: []string{`<w:tcMar><w:top w:w="150" w:type="dxa"/><w:left w:w="150" w:type="dxa"/>` +
				`<w:bottom w:w="150" w:type="dxa"/><w:right w:w="150" w:type="dxa"/></w:tcMar>`, `>a<`, `>b<`},
			wantNot: []string{`<w:tblCellMar>`},
		},
		{
			name:    "one side of padding leaves the others to the style",
			html:    `<style>td { padding-left: 20px }</style><table><tr><td>a</td></tr></table>`,
			want:    []string{`<w:tblCellMar><w:left w:w="300" w:type="dxa"/></w:tblCellMar>`},
			wantNot: []string{`<w:top w:w=`},
		},
		{
			name: "cellpadding pads every cell",
			html: `<table cellpadding="8"><tr><td>a</td><td>b</td></tr></table>`,
			want: []string{`<w:tblCellMar><w:top w:w="120" w:type="dxa"/><w:left w:w="120" w:type="dxa"/>`},
		},
		{
			name: "CSS padding wins over cellpadding, even zero",
			html: `<table cellpadding="8"><tr><td style="padding: 0">a</td><td>b</td></tr></table>`,
			want: []string{`<w:tcMar><w:top w:w="0" w:type="dxa"/>`, `>a<`,
				`<w:tcMar><w:top w:w="120" w:type="dxa"/>`, `>b<`},
		},
		{
			name:    "no padding writes no margins",
			html:    `<table><tr><td>a</td></tr></table>`,
			wantNot: []string{`<w:tblCellMar>`, `<w:tcMar>`},
		},
		{
			name: "huge padding is capped at an inch",
			html: `<table><tr><td style="padding: 9in">a</td></tr></table>`,
			want: []string{`<w:left w:w="1440" w:type="dxa"/>`},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			wantInOrder(t, body(t, tt.html, nil), tt.want, tt.wantNot)
		})
	}
}

// Padding makes a column wider than the same column without it.
func TestCellPaddingWidensColumns(t *testing.T) {
	row := `<tr><td>Quarterly</td><td>Revenue</td></tr>`
	plain := gridCols(body(t, `<table>`+row+`</table>`, nil))
	padded := gridCols(body(t, `<table style="border-collapse:collapse"><tr><td style="padding: 0 40px">Quarterly</td><td>Revenue</td></tr></table>`, nil))
	if len(plain) != 1 || len(padded) != 1 {
		t.Fatalf("expected one table each: %v %v", plain, padded)
	}
	if padded[0][0] <= plain[0][0] {
		t.Errorf("padded column %d should be wider than plain %d", padded[0][0], plain[0][0])
	}
	if padded[0][1] != plain[0][1] {
		t.Errorf("the unpadded column changed: %d vs %d", padded[0][1], plain[0][1])
	}
}

// sectPr returns the section properties of a converted document.
func sectPr(t *testing.T, html string, opts *Options) string {
	t.Helper()
	doc := string(convert(t, html, opts)["word/document.xml"])
	return doc[strings.Index(doc, "<w:sectPr>"):]
}

func TestPageRule(t *testing.T) {
	const a4 = `<w:pgSz w:w="11906" w:h="16838"/>`
	const a4Land = `<w:pgSz w:w="16838" w:h="11906" w:orient="landscape"/>`
	tests := []struct {
		name string
		html string
		opts *Options
		want string
	}{
		{"named size", `<style>@page { size: letter }</style>x`, nil, `<w:pgSz w:w="12240" w:h="15840"/>`},
		{"named size turned", `<style>@page { size: A4 landscape }</style>x`, nil, a4Land},
		{"orientation alone", `<style>@page { size: landscape }</style>x`, nil, a4Land},
		{"two lengths", `<style>@page { size: 8in 5in }</style>x`, nil, `<w:pgSz w:w="11520" w:h="7200" w:orient="landscape"/>`},
		{"one length is square", `<style>@page { size: 6in }</style>x`, nil, `<w:pgSz w:w="8640" w:h="8640"/>`},
		{"auto keeps the default", `<style>@page { size: auto }</style>x`, nil, a4},
		{"relative units are ignored", `<style>@page { size: 50em 20em }</style>x`, nil, a4},
		{"page selectors are ignored", `<style>@page :first { size: letter }</style>x`, nil, a4},
		{"later rules win", `<style>@page { size: letter } @page { size: a4 }</style>x`, nil, a4},
		{"margin boxes are skipped", `<style>@page { @top-center { content: "x" } size: legal }</style>x`, nil, `<w:pgSz w:w="12240" w:h="20160"/>`},
		{"inside @media print", `<style>@media print { @page { size: a5 } }</style>x`, nil, `<w:pgSz w:w="8391" w:h="11906"/>`},
		{"margin shorthand", `<style>@page { margin: 10mm 20mm }</style>x`, nil,
			`<w:pgMar w:top="567" w:right="1134" w:bottom="567" w:left="1134"`},
		{"margin with four values", `<style>@page { margin: 1in 2in 3in 0.5in }</style>x`, nil,
			`<w:pgMar w:top="1440" w:right="2880" w:bottom="4320" w:left="720"`},
		{"one margin side", `<style>@page { margin-left: 2cm }</style>x`, nil,
			`<w:pgMar w:top="1440" w:right="1440" w:bottom="1440" w:left="1134"`},
		{"options win over @page", `<style>@page { size: letter landscape; margin: 2in }</style>x`,
			&Options{Page: Page{Size: Legal, Margins: Margins{720, 720, 720, 720}}},
			`<w:pgSz w:w="20160" w:h="12240" w:orient="landscape"/><w:pgMar w:top="720"`},
		{"Landscape in options turns an @page size", `<style>@page { size: letter }</style>x`,
			&Options{Page: Page{Landscape: true}}, `<w:pgSz w:w="15840" w:h="12240" w:orient="landscape"/>`},
		{"margins too large for the page are dropped", `<style>@page { margin: 6in }</style>x`, nil,
			`<w:pgMar w:top="0" w:right="0" w:bottom="0" w:left="0"`},
		{"huge sizes are clamped", `<style>@page { size: 99999999999999999999in 5000in }</style>x`, nil, `<w:pgSz w:w="31680" w:h="31680"/>`},
		{"tiny sizes are clamped", `<style>@page { size: 0.01in 0.01in }</style>x`, nil, `<w:pgSz w:w="1440" w:h="1440"/>`},
		{"@page is ignored without full CSS", `<style>@page { size: letter }</style>x`, &Options{CSS: CSSInlineOnly}, a4},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := sectPr(t, tt.html, tt.opts); !strings.Contains(got, tt.want) {
				t.Errorf("want %s in\n%s", tt.want, got)
			}
		})
	}
}

func TestPageRuleWarnings(t *testing.T) {
	var got []string
	opts := &Options{Warn: func(w Warning) { got = append(got, w.String()) }}
	convert(t, `<style>@page :first { margin: 0 } @page { size: 10em; margin: 5% }</style>x`, opts)
	joined := strings.Join(got, "\n")
	for _, want := range []string{"page: @page rules for some pages only", "page: @page size 10em was ignored", "page: @page margin 5% was ignored"} {
		if !strings.Contains(joined, want) {
			t.Errorf("missing warning %q in\n%s", want, joined)
		}
	}
}

func TestTOC(t *testing.T) {
	toc := &Options{TOC: true}
	const begin = `<w:r><w:fldChar w:fldCharType="begin"/></w:r><w:r><w:instrText xml:space="preserve"> TOC \o "1-3" \h \z \u </w:instrText></w:r><w:r><w:fldChar w:fldCharType="separate"/></w:r>`
	const end = `<w:r><w:fldChar w:fldCharType="end"/></w:r>`
	tests := []struct {
		name    string
		html    string
		opts    *Options
		want    []string
		wantNot []string
	}{
		{
			name: "at the start, with an entry per heading linking to its bookmark",
			html: `<p>Intro</p><h1>One <em>big</em></h1><h2>Two</h2><h4>Deep</h4><h3>Three</h3>`,
			opts: toc,
			want: []string{
				`<w:p><w:pPr><w:pStyle w:val="TOC1"/></w:pPr>` + begin + `<w:hyperlink w:anchor="_Toc1" w:history="1"><w:r><w:t>One big</w:t></w:r></w:hyperlink></w:p>`,
				`<w:pStyle w:val="TOC2"/></w:pPr><w:hyperlink w:anchor="_Toc2" w:history="1"><w:r><w:t>Two</w:t>`,
				`<w:pStyle w:val="TOC3"/></w:pPr><w:hyperlink w:anchor="_Toc3" w:history="1"><w:r><w:t>Three</w:t></w:r></w:hyperlink>` + end + `</w:p>`,
				`>Intro<`,
				`<w:pStyle w:val="Heading1"/></w:pPr><w:bookmarkStart w:id="1" w:name="_Toc1"/>`, `big`, `<w:bookmarkEnd w:id="1"/></w:p>`,
				`<w:bookmarkStart w:id="2" w:name="_Toc2"/><w:r><w:t>Two</w:t></w:r><w:bookmarkEnd w:id="2"/>`,
				`>Deep<`,
				`<w:bookmarkStart w:id="3" w:name="_Toc3"/>`,
			},
			wantNot: []string{`>Deep</w:t></w:r></w:hyperlink>`},
		},
		{
			name:    "the level limit",
			html:    `<h1>A</h1><h2>B</h2>`,
			opts:    &Options{TOC: true, TOCLevels: 1},
			want:    []string{`TOC \o "1-1" \h \z \u`, `w:anchor="_Toc1"`, `>A</w:t></w:r></w:hyperlink>` + end},
			wantNot: []string{`w:anchor="_Toc2"`, `w:name="_Toc2"`},
		},
		{
			name:    "the marker is replaced, once",
			html:    `<h1>Title</h1><nav role="doc-toc"><ul><li><a href="#x">old list</a></li></ul></nav><h2 id="x">Part</h2><div role="doc-toc">second</div>`,
			opts:    toc,
			want:    []string{`>Title<`, begin, `>Part</w:t></w:r></w:hyperlink>`, `>second<`},
			wantNot: []string{`old list`},
		},
		{
			name:    "without the option the marker is ordinary content",
			html:    `<nav role="doc-toc"><a href="#x">old list</a></nav><h2 id="x">Part</h2>`,
			want:    []string{`old list`},
			wantNot: []string{`TOC \o`, `_Toc`},
		},
		{
			name: "no headings leaves an empty field",
			html: `<p>Nothing</p>`,
			opts: toc,
			want: []string{`<w:p>` + begin + end + `</w:p>`},
		},
		{
			name: "a heading that also has an id keeps both bookmarks",
			html: `<p><a href="#h">to</a></p><h1 id="h">Head</h1>`,
			opts: toc,
			want: []string{`<w:bookmarkStart w:id="1" w:name="_Toc1"/><w:bookmarkStart w:id="2" w:name="h"/><w:r><w:t>Head</w:t></w:r><w:bookmarkEnd w:id="2"/><w:bookmarkEnd w:id="1"/>`},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			wantInOrder(t, body(t, tt.html, tt.opts), tt.want, tt.wantNot)
		})
	}

	styles := string(convert(t, `<h1>A</h1>`, toc)["word/styles.xml"])
	for lvl := range 9 {
		if want := `w:styleId="TOC` + string(rune('1'+lvl)) + `"`; !strings.Contains(styles, want) {
			t.Errorf("missing %s in styles", want)
		}
	}
	if s := string(convert(t, `<h1>A</h1>`, nil)["word/styles.xml"]); strings.Contains(s, `TOC1`) {
		t.Error("TOC styles without a table of contents")
	}
}

func TestHighlightPalette(t *testing.T) {
	const kw = `<w:color w:val="8A2BA6"/>`
	tests := []struct {
		name    string
		html    string
		want    []string
		wantNot []string
	}{
		{
			name: "highlight.js without a stylesheet",
			html: `<pre><code class="hljs language-go"><span class="hljs-keyword">func</span> <span class="hljs-title function_">main</span>() <span class="hljs-comment">// hi</span></code></pre>`,
			want: []string{kw, `>func<`, `<w:color w:val="1F5FAD"/>`, `>main<`,
				`<w:i/><w:iCs/><w:color w:val="6A6F75"/>`, `>// hi<`},
		},
		{
			name: "highlight.js 11 class titles are types",
			html: `<pre><code><span class="hljs-title class_">Point</span></code></pre>`,
			want: []string{`<w:color w:val="0B7A80"/>`, `>Point<`},
		},
		{
			name: "Prism without a stylesheet",
			html: `<pre class="language-js"><code class="language-js"><span class="token keyword">const</span> x <span class="token operator">=</span> <span class="token string">"s"</span><span class="token punctuation">;</span></code></pre>`,
			want: []string{kw, `>const<`, `x =`, `<w:color w:val="1E7B34"/>`, `>&quot;s&quot;<`},
		},
		{
			name: "nested tokens take the innermost kind",
			html: `<pre><code><span class="token string">"a <span class="token number">1</span> b"</span></code></pre>`,
			want: []string{`<w:color w:val="1E7B34"/>`, `&quot;a `, `<w:color w:val="A04A00"/>`, `>1<`, `<w:color w:val="1E7B34"/>`, ` b&quot;`},
		},
		{
			name:    "the author's colours win",
			html:    `<style>.hljs-keyword { color: #ff0000 } .token.string { color: #0000ff }</style><pre><code><span class="hljs-keyword">if</span> <span class="token string">"s"</span></code></pre>`,
			want:    []string{`<w:color w:val="FF0000"/>`, `>if<`, `<w:color w:val="0000FF"/>`},
			wantNot: []string{kw, `1E7B34`},
		},
		{
			name:    "an author colour on the block reaches tokens the palette leaves alone",
			html:    `<pre style="color:#333333"><code>a <span class="token punctuation">;</span></code></pre>`,
			wantNot: []string{kw},
		},
		{
			name:    "token classes outside code are ordinary",
			html:    `<p><span class="token keyword">word</span> <span class="hljs-string">x</span></p>`,
			wantNot: []string{`<w:color`},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			wantInOrder(t, body(t, tt.html, nil), tt.want, tt.wantNot)
		})
	}
	if doc := body(t, `<pre><code><span class="hljs-keyword">x</span></code></pre>`, &Options{CSS: CSSNone}); strings.Contains(doc, kw) {
		t.Error("no palette when CSS is off")
	}
}

// notesOf converts html and returns the body of document.xml and
// footnotes.xml, after checking the package.
func notesOf(t *testing.T, html string) (doc, notes string) {
	t.Helper()
	parts := convert(t, html, nil)
	checkPackage(t, parts)
	doc = string(parts["word/document.xml"])
	doc = doc[strings.Index(doc, "<w:body>"):]
	return doc, string(parts["word/footnotes.xml"])
}

const noteRef1 = `<w:r><w:rPr><w:rStyle w:val="FootnoteReference"/></w:rPr><w:footnoteReference w:id="1"/></w:r>`
const noteMark = `<w:p><w:pPr><w:pStyle w:val="FootnoteText"/></w:pPr><w:r><w:rPr><w:rStyle w:val="FootnoteReference"/></w:rPr><w:footnoteRef/></w:r><w:r><w:t xml:space="preserve"> </w:t></w:r>`

func TestFootnotes(t *testing.T) {
	tests := []struct {
		name             string
		html             string
		doc, notes       []string
		docNot, notesNot []string
	}{
		{
			name: "DPUB-ARIA roles and pandoc classes",
			html: `<p>Text<a href="#fn1" class="footnote-ref" id="fnref1" role="doc-noteref"><sup>1</sup></a> more.</p>
<section id="footnotes" class="footnotes footnotes-end-of-document" role="doc-endnotes"><hr /><ol>
<li id="fn1"><p>The note.<a href="#fnref1" class="footnote-back" role="doc-backlink">↩︎</a></p></li></ol></section>`,
			doc:      []string{`<w:t>Text</w:t></w:r>` + noteRef1 + `<w:r><w:t xml:space="preserve"> more.</w:t>`},
			docNot:   []string{`The note`, `<w:pBdr>`, `>1<`, `fnref1`},
			notes:    []string{`<w:footnote w:id="1">` + noteMark + `<w:r><w:t>The note.</w:t></w:r></w:p></w:footnote>`},
			notesNot: []string{`↩`, `w:hyperlink`},
		},
		{
			name: "GitHub's data attributes",
			html: `<p>A<sup><a href="#user-content-fn-1" id="user-content-fnref-1" data-footnote-ref aria-describedby="footnote-label">1</a></sup></p>
<section data-footnotes class="footnotes"><h2 id="footnote-label" class="sr-only">Footnotes</h2><ol>
<li id="user-content-fn-1"><p>Note <a href="#user-content-fnref-1" data-footnote-backref class="data-footnote-backref">↩</a></p></li></ol></section>`,
			doc:    []string{`<w:t>A</w:t></w:r>` + noteRef1},
			docNot: []string{`Footnotes`, `Note`},
			notes:  []string{noteMark + `<w:r><w:t>Note</w:t>`},
		},
		{
			name:   "markdown-it: the class on the sup",
			html:   `<p>A<sup class="footnote-ref"><a href="#fn1" id="fnref1">[1]</a></sup></p><hr class="footnotes-sep"><section class="footnotes"><ol class="footnotes-list"><li id="fn1" class="footnote-item"><p>N <a href="#fnref1" class="footnote-backref">↩︎</a></p></li></ol></section>`,
			doc:    []string{noteRef1},
			docNot: []string{`[1]`},
			notes:  []string{`<w:t>N</w:t>`},
		},
		{
			name: "Python-Markdown and kramdown",
			html: `<p>A<sup id="fnref:1"><a class="footnote-ref" href="#fn:1">1</a></sup> B<sup id="fnref:2"><a href="#fn:2" class="footnote" rel="footnote" role="doc-noteref">2</a></sup></p>
<div class="footnote"><hr><ol><li id="fn:1"><p>One&#160;<a class="footnote-backref" href="#fnref:1">&#8617;</a></p></li></ol></div>
<div class="footnotes" role="doc-endnotes"><ol><li id="fn:2" role="doc-endnote"><p>Two&nbsp;<a href="#fnref:2" class="reversefootnote" role="doc-backlink">&#8617;</a></p></li></ol></div>`,
			doc:      []string{noteRef1, `<w:footnoteReference w:id="2"/>`},
			docNot:   []string{`One`, `Two`, `w:name="fnref`},
			notes:    []string{`<w:footnote w:id="1">`, `>One`, `<w:footnote w:id="2">`, `>Two`},
			notesNot: []string{`↩`},
		},
		{
			name:   "a missing target keeps the reference's text",
			html:   `<p>A<a role="doc-noteref" href="#nope"><sup>7</sup></a></p>`,
			doc:    []string{`<w:vertAlign w:val="superscript"/>`, `>7<`},
			docNot: []string{`footnoteReference`},
		},
		{
			name: "notes with blocks, lists and links",
			html: `<p>A<a role="doc-noteref" href="#n">1</a></p><section role="doc-endnotes"><ol><li id="n"><p>First <a href="https://example.com/">link</a>.</p><ul><li>item</li></ul><p>Last.</p></li></ol></section>`,
			doc:  []string{noteRef1},
			notes: []string{noteMark + `<w:r><w:t xml:space="preserve">First </w:t></w:r><w:hyperlink r:id="rId1"`, `>link<`,
				`<w:pStyle w:val="ListParagraph"/><w:numPr>`, `>item<`, `<w:pStyle w:val="FootnoteText"/></w:pPr><w:r><w:t>Last.</w:t>`},
		},
		{
			name:  "an image in a note",
			html:  `<p>A<a role="doc-noteref" href="#n">1</a></p><section role="doc-endnotes"><ol><li id="n"><img src="` + pngDataURI + `" alt="dot"></li></ol></section>`,
			notes: []string{noteMark, `<a:blip r:embed="rId1"`},
		},
		{
			name: "a note starting with a table gets a paragraph for its mark",
			html: `<p>A<a role="doc-noteref" href="#n">1</a></p><section role="doc-endnotes"><ol><li id="n"><table><tr><td>c</td></tr></table></li></ol></section>`,
			notes: []string{`<w:footnote w:id="1">` + noteMark[:len(noteMark)-len(`<w:r><w:t xml:space="preserve"> </w:t></w:r>`)] +
				`<w:r><w:t xml:space="preserve"> </w:t></w:r></w:p><w:tbl>`, `</w:tbl><w:p>`},
		},
		{
			name: "a note referred to twice is one footnote; the second reference links to the first",
			html: `<p>A<a role="doc-noteref" href="#n">1</a> B<a role="doc-noteref" href="#n">1</a></p><section role="doc-endnotes"><ol><li id="n">N</li></ol></section>`,
			doc: []string{`<w:bookmarkStart w:id="1" w:name="_Note1"/><w:bookmarkEnd w:id="1"/>` + noteRef1, ` B`,
				`<w:hyperlink w:anchor="_Note1" w:history="1"><w:r><w:rPr><w:rStyle w:val="Hyperlink"/><w:vertAlign w:val="superscript"/></w:rPr><w:t>1</w:t>`},
			notes: []string{`<w:footnote w:id="1">`},
		},
		{
			name:   "notes nobody refers to stay, and so does their section",
			html:   `<p>A<a role="doc-noteref" href="#a">1</a></p><section role="doc-endnotes"><ol><li id="a">used</li><li id="b">unused</li></ol></section>`,
			doc:    []string{noteRef1, `>unused<`},
			docNot: []string{`>used<`},
			notes:  []string{`>used<`},
		},
		{
			name:     "a reference inside a note is flattened",
			html:     `<p>A<a role="doc-noteref" href="#a">1</a></p><section role="doc-endnotes"><ol><li id="a">outer<a role="doc-noteref" href="#b">2</a></li><li id="b">inner</li></ol></section>`,
			doc:      []string{noteRef1, `>inner<`},
			notes:    []string{`>outer`, `2`},
			notesNot: []string{`<w:footnote w:id="2">`},
		},
		{
			name:  "notes are numbered in the order of their references",
			html:  `<p>A<a role="doc-noteref" href="#y">1</a> B<a role="doc-noteref" href="#x">2</a></p><section role="doc-endnotes"><ol><li id="x">ex</li><li id="y">why</li></ol></section>`,
			notes: []string{`<w:footnote w:id="1">`, `>why<`, `<w:footnote w:id="2">`, `>ex<`},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			doc, notes := notesOf(t, tt.html)
			wantInOrder(t, doc, tt.doc, tt.docNot)
			wantInOrder(t, notes, tt.notes, tt.notesNot)
		})
	}
	parts := convert(t, `<p>A<a role="doc-noteref" href="#n">1</a></p><section role="doc-endnotes"><ol><li id="n">N</li></ol></section>`, nil)
	styles := string(parts["word/styles.xml"])
	for _, want := range []string{`w:styleId="FootnoteText"><w:name w:val="footnote text"/>`, `w:styleId="FootnoteReference"><w:name w:val="footnote reference"/>`} {
		if !strings.Contains(styles, want) {
			t.Errorf("missing %s in styles", want)
		}
	}
	if _, ok := convert(t, `<p>x</p>`, nil)["word/footnotes.xml"]; ok {
		t.Error("footnotes.xml without footnotes")
	}
}

// The kind and the colour of an underline are kept, and a double line through
// the text.
func TestTextDecoration(t *testing.T) {
	tests := []struct{ html, want string }{
		{`<u>x</u>`, `<w:u w:val="single"/>`},
		{`<u style="text-decoration: underline double #ff0000">x</u>`, `<w:u w:val="double" w:color="FF0000"/>`},
		{`<span style="text-decoration: underline wavy">x</span>`, `<w:u w:val="wave"/>`},
		{`<u style="text-decoration-style: dotted; text-decoration-color: rgb(0, 128, 0)">x</u>`, `<w:u w:val="dotted" w:color="008000"/>`},
		{`<span style="text-decoration-line: underline; text-decoration-style: dashed">x</span>`, `<w:u w:val="dash"/>`},
		{`<u style="text-decoration: underline blue">x</u>`, `<w:u w:val="single" w:color="0000FF"/>`},
		{`<u style="text-decoration-style: double; text-decoration: underline">x</u>`, `<w:u w:val="single"/>`},
		{`<u style="text-decoration-style: double"><span>x</span></u>`, `<w:u w:val="double"/>`},
		{`<span style="text-decoration: underline wavy"><u>x</u></span>`, `<w:u w:val="single"/>`},
		{`<a href="https://example.com/" style="text-decoration-style: dotted">x</a>`, `<w:rStyle w:val="Hyperlink"/><w:u w:val="dotted"/>`},
		{`<s>x</s>`, `<w:strike/>`},
		{`<s style="text-decoration-style: double">x</s>`, `<w:dstrike/>`},
		{`<span style="text-decoration: line-through double">x</span>`, `<w:dstrike/>`},
		{`<u><s style="text-decoration-style: double">x</s></u>`, `<w:dstrike/><w:u w:val="single"/>`},
	}
	for _, tt := range tests {
		if got := body(t, "<p>"+tt.html+"</p>", nil); !strings.Contains(got, "<w:rPr>"+tt.want+"</w:rPr>") {
			t.Errorf("%s: got %s, want %s", tt.html, got, tt.want)
		}
	}
}

// Word takes the height of an empty paragraph from its mark.
func TestEmptyParagraphSize(t *testing.T) {
	tests := []struct{ html, want string }{
		{`<p><br></p>`, `<w:p></w:p>`},
		{`<p style="font-size: 24pt"><br></p>`, `<w:p><w:pPr><w:rPr><w:sz w:val="48"/><w:szCs w:val="48"/></w:rPr></w:pPr></w:p>`},
		{`<p style="font-size: 6pt"><br></p>`, `<w:p><w:pPr><w:rPr><w:sz w:val="12"/><w:szCs w:val="12"/></w:rPr></w:pPr></w:p>`},
		{`<p style="text-align: center; font-family: Georgia"><br></p>`, `<w:jc w:val="center"/><w:rPr><w:rFonts w:ascii="Georgia" w:hAnsi="Georgia" w:eastAsia="Georgia" w:cs="Georgia"/></w:rPr></w:pPr></w:p>`},
		{`<p><span style="font-size: 24pt"><br></span></p>`, `<w:rPr><w:sz w:val="48"/><w:szCs w:val="48"/></w:rPr></w:pPr></w:p>`},
		{`<h1><br></h1>`, `<w:p><w:pPr><w:pStyle w:val="Heading1"/></w:pPr></w:p>`},
		{`<p style="font-size: 24pt">x</p>`, `<w:p><w:r><w:rPr><w:sz w:val="48"/><w:szCs w:val="48"/></w:rPr><w:t>x</w:t></w:r></w:p>`},
	}
	for _, tt := range tests {
		if got := body(t, tt.html, nil); !strings.Contains(got, tt.want) {
			t.Errorf("%s: got %s, want %s", tt.html, got, tt.want)
		}
	}
}

// The bookmark of an element is around its text.
func TestBookmarks(t *testing.T) {
	const start, end = `<w:bookmarkStart w:id="1" w:name="b"/>`, `<w:bookmarkEnd w:id="1"/>`
	tests := []struct{ name, html, want string }{
		{"text", `<p>a <span id="b">target</span> c</p>`, `<w:r><w:t xml:space="preserve">a </w:t></w:r>` + start + `<w:r><w:t>target</w:t></w:r>` + end + `<w:r><w:t xml:space="preserve"> c</w:t></w:r>`},
		{"at the start of a paragraph", `<p><span id="b">target</span> c</p>`, `<w:p>` + start + `<w:r><w:t>target</w:t></w:r>` + end},
		{"formatting in it", `<p><span id="b">x <b>y</b></span>z</p>`, start + `<w:r><w:t xml:space="preserve">x </w:t></w:r><w:r><w:rPr><w:b/><w:bCs/></w:rPr><w:t>y</w:t></w:r>` + end + `<w:r><w:t>z</w:t></w:r>`},
		{"without text", `<p>a<span id="b"></span>c</p>`, `<w:r><w:t>a</w:t></w:r>` + start + end + `<w:r><w:t>c</w:t></w:r>`},
		{"a line break and spaces", `<p>a <span id="b"> x <br></span>y</p>`, start + `<w:r><w:t>x</w:t></w:r><w:r><w:br/></w:r>` + end + `<w:r><w:t>y</w:t></w:r>`},
		{"in a link", `<p><a href="https://example.com/">x <span id="b">y</span> z</a></p>`, `<w:t xml:space="preserve">x </w:t></w:r>` + start + `<w:r><w:rPr><w:rStyle w:val="Hyperlink"/></w:rPr><w:t>y</w:t></w:r>` + end + `<w:r><w:rPr><w:rStyle w:val="Hyperlink"/></w:rPr><w:t xml:space="preserve"> z</w:t></w:r></w:hyperlink>`},
		{"around a link", `<p><span id="b">x <a href="https://example.com/">y</a></span> z</p>`, `<w:t>y</w:t></w:r></w:hyperlink>` + end + `<w:r><w:t xml:space="preserve"> z`},
		{"a named anchor", `<p><a name="b">x</a> y</p>`, start + `<w:r><w:t>x</w:t></w:r>` + end},
		{"around paragraphs", `<span id="b"><p>x</p><p>y</p></span>`, `<w:p>` + start + end + `<w:r><w:t>x</w:t></w:r></w:p>`},
		{"a paragraph", `<p id="b">x <b>y</b></p>`, `<w:p>` + start + `<w:r><w:t xml:space="preserve">x </w:t></w:r><w:r><w:rPr><w:b/><w:bCs/></w:rPr><w:t>y</w:t></w:r>` + end + `</w:p>`},
		{"a heading", `<h2 id="b">x</h2>`, start + `<w:r><w:t>x</w:t></w:r>` + end + `</w:p>`},
		{"a paragraph without text", `<p id="b"></p><p>x</p>`, `<w:p>` + start + end + `<w:r><w:t>x</w:t></w:r></w:p>`},
		{"a block around paragraphs", `<div id="b"><p>x</p><p>y</p></div>`, `<w:p>` + start + end + `<w:r><w:t>x</w:t></w:r></w:p>`},
	}
	for _, tt := range tests {
		parts := convert(t, tt.html+`<p><a href="#b">go</a></p>`, nil)
		checkPackage(t, parts)
		if got := string(parts["word/document.xml"]); !strings.Contains(got, tt.want) {
			t.Errorf("%s: got %s\nwant %s", tt.name, got[strings.Index(got, "<w:body>"):], tt.want)
		}
		if got := string(parts["word/document.xml"]); strings.Count(got, "<w:bookmarkStart") != 1 || strings.Count(got, "<w:bookmarkEnd") != 1 {
			t.Errorf("%s: a bookmark without a start or an end", tt.name)
		}
	}
}
