package htmltodocx

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/xml"
	"flag"
	"image/png"
	"io"
	"net/url"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"reflect"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"
)

var update = flag.Bool("update", false, "rewrite the golden files in testdata/golden")

var fixedTime = time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)

// convert runs a conversion with reproducible settings and returns the parts
// of the resulting package by name.
func convert(t testing.TB, html string, opts *Options) map[string][]byte {
	t.Helper()
	var o Options
	if opts != nil {
		o = *opts
	}
	o.Created = fixedTime
	data, err := ConvertString(context.Background(), html, &o)
	if err != nil {
		t.Fatalf("ConvertString: %v", err)
	}
	return unzip(t, data)
}

func unzip(t testing.TB, data []byte) map[string][]byte {
	t.Helper()
	zr, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		t.Fatalf("output is not a zip file: %v", err)
	}
	parts := map[string][]byte{}
	for _, f := range zr.File {
		// A stored entry with its sizes after the data cannot be read in
		// order, and LibreOffice refuses the whole file.
		if f.Method == zip.Store && f.Flags&0x8 != 0 {
			t.Errorf("%s: stored entry with a data descriptor", f.Name)
		}
		rc, err := f.Open()
		if err != nil {
			t.Fatal(err)
		}
		b, err := io.ReadAll(rc)
		rc.Close()
		if err != nil {
			t.Fatal(err)
		}
		parts[f.Name] = b
	}
	return parts
}

// body returns the contents of w:body, without the trailing section
// properties, which is the part most tests care about.
func body(t testing.TB, html string, opts *Options) string {
	t.Helper()
	doc := string(convert(t, html, opts)["word/document.xml"])
	start := strings.Index(doc, "<w:body>")
	end := strings.Index(doc, "<w:sectPr>")
	if start < 0 || end < 0 {
		t.Fatalf("unexpected document.xml: %s", doc)
	}
	return doc[start+len("<w:body>") : end]
}

// paragraphs returns the text of every paragraph in document order. Line
// breaks read as "\n" and tabs as "\t".
func paragraphs(t testing.TB, html string) []string {
	t.Helper()
	doc := convert(t, html, nil)["word/document.xml"]
	dec := xml.NewDecoder(bytes.NewReader(doc))
	var out []string
	var cur strings.Builder
	inText, inProps := false, false
	for {
		tok, err := dec.Token()
		if err == io.EOF {
			break
		}
		if err != nil {
			t.Fatalf("document.xml is not well formed: %v", err)
		}
		switch v := tok.(type) {
		case xml.StartElement:
			switch v.Name.Local {
			case "p":
				cur.Reset()
			case "pPr":
				inProps = true // its w:tab elements are tab stops, not tabs
			case "t":
				inText = true
			case "br":
				cur.WriteByte('\n')
			case "tab":
				if !inProps {
					cur.WriteByte('\t')
				}
			}
		case xml.EndElement:
			switch v.Name.Local {
			case "pPr":
				inProps = false
			case "p":
				out = append(out, cur.String())
			case "t":
				inText = false
			}
		case xml.CharData:
			if inText {
				cur.Write(v)
			}
		}
	}
	return out
}

func wellFormed(t testing.TB, name string, data []byte) {
	t.Helper()
	dec := xml.NewDecoder(bytes.NewReader(data))
	for {
		_, err := dec.Token()
		if err == io.EOF {
			return
		}
		if err != nil {
			t.Fatalf("%s is not well-formed XML: %v", name, err)
		}
	}
}

// checkPackage verifies the structural rules every output must satisfy.
func checkPackage(t testing.TB, parts map[string][]byte) {
	t.Helper()
	for _, need := range []string{
		"[Content_Types].xml", "_rels/.rels", "word/document.xml",
		"word/_rels/document.xml.rels", "word/styles.xml", "word/settings.xml",
		"docProps/core.xml", "docProps/app.xml",
	} {
		if _, ok := parts[need]; !ok {
			t.Fatalf("package is missing %s", need)
		}
	}
	for name, data := range parts {
		if strings.HasSuffix(name, ".xml") || strings.HasSuffix(name, ".rels") {
			wellFormed(t, name, data)
		}
	}
	doc := string(parts["word/document.xml"])
	rels := string(parts["word/_rels/document.xml.rels"])
	// Every relationship a part uses must be declared, and every media
	// file it points at must exist.
	checkRels := func(part, rels string) {
		for _, attr := range []string{`r:id="`, `r:embed="`} {
			rest := part
			for {
				i := strings.Index(rest, attr)
				if i < 0 {
					break
				}
				rest = rest[i+len(attr):]
				id := rest[:strings.IndexByte(rest, '"')]
				j := strings.Index(rels, `Id="`+id+`"`)
				if j < 0 {
					t.Fatalf("a part uses undeclared relationship %s", id)
				}
				rel := rels[j:]
				rel = rel[:strings.Index(rel, "/>")]
				if k := strings.Index(rel, `Target="media/`); k >= 0 {
					target := rel[k+len(`Target="`):]
					target = target[:strings.IndexByte(target, '"')]
					if _, ok := parts["word/"+target]; !ok {
						t.Fatalf("relationship %s points at missing %s", id, target)
					}
				}
			}
		}
	}
	checkRels(doc, rels)
	// Parts copied from a reference document, such as headers, and our own.
	for name, data := range parts {
		if regexp.MustCompile(`^word/(header|footer)\d+\.xml$`).MatchString(name) &&
			!strings.Contains(string(parts["[Content_Types].xml"]), `<Override PartName="/`+name+`"`) {
			t.Fatalf("%s has no content type", name)
		}
		dir, base := path.Split(name)
		if !strings.HasPrefix(name, "word/") || !strings.HasSuffix(name, ".xml") || strings.Contains(name, "_rels/") ||
			name == "word/document.xml" || name == "word/footnotes.xml" {
			continue
		}
		if r, ok := parts[dir+"_rels/"+base+".rels"]; ok {
			checkRels(string(data), string(r))
		} else if strings.Contains(string(data), ` r:id="`) || strings.Contains(string(data), ` r:embed="`) {
			t.Fatalf("%s uses relationships but has none", name)
		}
	}
	notes, hasNotes := parts["word/footnotes.xml"]
	if strings.Contains(doc, "<w:footnoteReference") != hasNotes {
		t.Fatalf("footnote references and footnotes.xml disagree (part present: %v)", hasNotes)
	}
	if hasNotes {
		n := string(notes)
		checkRels(n, string(parts["word/_rels/footnotes.xml.rels"]))
		if !strings.Contains(rels, `Target="footnotes.xml"`) ||
			!strings.Contains(string(parts["[Content_Types].xml"]), `PartName="/word/footnotes.xml"`) {
			t.Fatal("footnotes.xml is not declared")
		}
		if !strings.Contains(n, `w:type="separator" w:id="-1"`) || !strings.Contains(n, `w:type="continuationSeparator" w:id="0"`) ||
			!strings.Contains(string(parts["word/settings.xml"]), `<w:footnotePr><w:footnote w:id="-1"/><w:footnote w:id="0"/></w:footnotePr>`) {
			t.Fatal("footnotes.xml lacks the separators")
		}
		// Every reference has its footnote, and every footnote one reference.
		refs := regexp.MustCompile(`<w:footnoteReference w:id="(\d+)"/>`).FindAllStringSubmatch(doc, -1)
		seen := map[string]bool{}
		for _, m := range refs {
			if seen[m[1]] {
				t.Fatalf("footnote %s is referred to twice", m[1])
			}
			seen[m[1]] = true
			if !strings.Contains(n, `<w:footnote w:id="`+m[1]+`">`) {
				t.Fatalf("footnote %s is missing", m[1])
			}
		}
		if got := strings.Count(n, `<w:footnote w:id="`); got != len(refs) {
			t.Fatalf("%d footnotes for %d references", got, len(refs))
		}
		if strings.Contains(n, "</w:tbl></w:footnote>") {
			t.Fatal("a footnote does not end with a paragraph")
		}
	}
	if strings.Contains(doc, "<w:numId") {
		if _, ok := parts["word/numbering.xml"]; !ok {
			t.Fatal("document has lists but no numbering.xml")
		}
	}
	// A table cell must end with a paragraph.
	if strings.Contains(doc, "</w:tbl></w:tc>") || strings.Contains(doc, "</w:tcPr></w:tc>") {
		t.Fatal("a table cell does not end with a paragraph")
	}
	if strings.Contains(doc, "</w:tbl><w:tbl>") {
		t.Fatal("two tables are adjacent with no paragraph between them")
	}
}

func testdataFiles(t testing.TB) []string {
	t.Helper()
	files, err := filepath.Glob("testdata/*.html")
	if err != nil || len(files) == 0 {
		t.Fatalf("no test inputs found: %v", err)
	}
	return files
}

// TestGolden converts every file in testdata and compares document.xml with
// the stored result. Run "go test -update" after an intended change and
// review the diff.
func TestGolden(t *testing.T) {
	for _, file := range testdataFiles(t) {
		name := strings.TrimSuffix(filepath.Base(file), ".html")
		t.Run(name, func(t *testing.T) {
			src, err := os.ReadFile(file)
			if err != nil {
				t.Fatal(err)
			}
			parts := convert(t, string(src), &Options{Resources: DirLoader("testdata")})
			checkPackage(t, parts)
			// One element per line keeps diffs of the golden files readable.
			got := strings.ReplaceAll(string(parts["word/document.xml"]), "><", ">\n<") + "\n"
			golden := filepath.Join("testdata", "golden", name+".xml")
			if *update {
				if err := os.MkdirAll(filepath.Dir(golden), 0o755); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(golden, []byte(got), 0o644); err != nil {
					t.Fatal(err)
				}
				return
			}
			want, err := os.ReadFile(golden)
			if err != nil {
				t.Fatalf("%v (run go test -update to create it)", err)
			}
			if got != string(want) {
				t.Errorf("document.xml differs from %s; run go test -update and review the diff\n%s",
					golden, firstDiff(got, string(want)))
			}
		})
	}
}

func firstDiff(got, want string) string {
	g, w := strings.Split(got, "\n"), strings.Split(want, "\n")
	for i := 0; i < len(g) && i < len(w); i++ {
		if g[i] != w[i] {
			return "line " + strconv.Itoa(i+1) + ":\n  got:  " + g[i] + "\n  want: " + w[i]
		}
	}
	return "lengths differ: got " + strconv.Itoa(len(g)) + " lines, want " + strconv.Itoa(len(w))
}

func TestReproducible(t *testing.T) {
	src, err := os.ReadFile("testdata/kitchen-sink.html")
	if err != nil {
		t.Fatal(err)
	}
	opts := &Options{Created: fixedTime}
	a, err := ConvertString(context.Background(), string(src), opts)
	if err != nil {
		t.Fatal(err)
	}
	b, err := ConvertString(context.Background(), string(src), opts)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(a, b) {
		t.Error("two conversions of the same input differ")
	}
}

func TestWhitespace(t *testing.T) {
	tests := []struct {
		name string
		html string
		want []string
	}{
		{"collapse", "<p>  a   b \n\t c  </p>", []string{"a b c"}},
		{"across inline", "<p>a <b> b </b> c</p>", []string{"a b c"}},
		{"space only between inlines", "<p><b>a</b> <i>b</i></p>", []string{"a b"}},
		{"no space invented", "<p><b>a</b><i>b</i></p>", []string{"ab"}},
		{"between blocks", "<div>a</div>   <div>b</div>", []string{"a", "b"}},
		{"implicit paragraphs", "text <p>para</p> more", []string{"text", "para", "more"}},
		{"nbsp kept", "<p>a&nbsp;&nbsp;b</p>", []string{"a\u00a0\u00a0b"}},
		{"nbsp only", "<p>&nbsp;</p>", []string{"\u00a0"}},
		{"empty paragraph dropped", "<p></p><p>   </p><p>x</p>", []string{"x"}},
		{"br", "<p>a <br> b</p>", []string{"a\nb"}},
		{"trailing br", "<p>a<br></p><p>b</p>", []string{"a", "b"}},
		{"double br", "<p>a<br><br>b</p>", []string{"a\n\nb"}},
		{"lone br", "<p>a</p><br><p>b</p>", []string{"a", "", "b"}},
		{"pre", "<pre>\n  a\n\tb\n</pre>", []string{"  a\n\tb"}},
		{"pre keeps blank line", "<pre>a\n\nb</pre>", []string{"a\n\nb"}},
		{"block in inline", "<span>a<div>b</div>c</span>", []string{"a", "b", "c"}},
		{"q", "<p>say <q>hi</q></p>", []string{"say \u201Chi\u201D"}},
		{"entities", "<p>&lt;a&gt; &amp; &quot;b&quot;</p>", []string{`<a> & "b"`}},
		{"unknown tag", "<p>a <frob>b</frob> c</p>", []string{"a b c"}},
		{"script and style skipped", "<p>a</p><script>x</script><style>p{}</style><p>b</p>", []string{"a", "b"}},
		{"hidden", `<p>a</p><p hidden>b</p><p style="display:none">c</p>`, []string{"a"}},
		{"noscript shown", "<noscript><p>fallback</p></noscript>", []string{"fallback"}},
		{"fragment", "just text", []string{"just text"}},
		{"empty input", "", nil},
		{"alt for missing image", `<p>x <img src="a.png" alt="ALT"> y</p>`, []string{"x ALT y"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := paragraphs(t, tt.html)
			if strings.Join(got, "|") != strings.Join(tt.want, "|") || len(got) != len(tt.want) {
				t.Errorf("got %q, want %q", got, tt.want)
			}
		})
	}
}

func TestStructure(t *testing.T) {
	tests := []struct {
		name    string
		html    string
		want    []string // substrings that must appear, in order
		wantNot []string
	}{
		{
			name: "heading style and bookmark",
			html: `<h2 id="intro">Intro</h2>`,
			want: []string{`<w:pStyle w:val="Heading2"/>`, `<w:bookmarkStart w:id="1" w:name="intro"/>`, `<w:t>Intro</w:t>`},
		},
		{
			name: "bold is not repeated on headings",
			html: `<h1>Title</h1>`,
			want: []string{`<w:r><w:t>Title</w:t></w:r>`},
		},
		{
			name: "external link",
			html: `<a href="https://example.com/">x</a>`,
			want: []string{`<w:hyperlink r:id="rId3" w:history="1">`, `<w:rStyle w:val="Hyperlink"/>`},
		},
		{
			name: "internal link",
			html: `<a href="#t">go</a><p id="t">target</p>`,
			want: []string{`<w:hyperlink w:anchor="t" w:history="1">`, `<w:bookmarkStart w:id="1" w:name="t"/>`},
		},
		{
			name:    "dangling internal link is plain text",
			html:    `<a href="#missing">go</a>`,
			want:    []string{`<w:t>go</w:t>`},
			wantNot: []string{`<w:hyperlink`},
		},
		{
			name:    "javascript link is plain text",
			html:    `<a href="javascript:alert(1)">go</a>`,
			wantNot: []string{`<w:hyperlink`},
		},
		{
			name:    "ids nobody links to get no bookmark",
			html:    `<p id="x">a</p>`,
			wantNot: []string{`bookmarkStart`},
		},
		{
			name: "bullet list",
			html: `<ul><li>a</li><li>b</li></ul>`,
			want: []string{`<w:pStyle w:val="ListParagraph"/><w:numPr><w:ilvl w:val="0"/><w:numId w:val="1"/></w:numPr>`, `<w:t>a</w:t>`, `<w:numId w:val="1"/>`, `<w:t>b</w:t>`},
		},
		{
			name: "nested list level",
			html: `<ul><li>a<ol><li>b</li></ol></li></ul>`,
			want: []string{`<w:ilvl w:val="0"/><w:numId w:val="1"/>`, `<w:ilvl w:val="1"/><w:numId w:val="2"/>`},
		},
		{
			name: "separate ordered lists restart",
			html: `<ol><li>a</li></ol><ol><li>b</li></ol>`,
			want: []string{`<w:numId w:val="1"/>`, `<w:numId w:val="2"/>`},
		},
		{
			name: "second paragraph of an item is indented, not numbered",
			html: `<ul><li><p>a</p><p>b</p></li></ul>`,
			want: []string{`<w:numPr>`, `<w:t>a</w:t>`, `<w:pStyle w:val="ListParagraph"/><w:ind w:left="720"/></w:pPr><w:r><w:t>b</w:t>`},
		},
		{
			name: "colspan and rowspan",
			html: `<table><tr><td colspan="2">a</td><td rowspan="2">b</td></tr><tr><td>c</td><td>d</td></tr></table>`,
			want: []string{`<w:gridSpan w:val="2"/>`, `<w:vMerge w:val="restart"/>`, `<w:t>c</w:t>`, `<w:t>d</w:t>`, `<w:vMerge/>`},
		},
		{
			name: "short rows are padded",
			html: `<table><tr><td>a</td><td>b</td></tr><tr><td>c</td></tr></table>`,
			want: []string{`<w:t>c</w:t></w:r></w:p></w:tc><w:tc><w:tcPr><w:tcW w:w="0" w:type="auto"/></w:tcPr><w:p/></w:tc></w:tr>`},
		},
		{
			name: "header row repeats",
			html: `<table><thead><tr><th>h</th></tr></thead><tr><td>d</td></tr></table>`,
			want: []string{`<w:trPr><w:tblHeader/></w:trPr>`, `<w:b/>`},
		},
		{
			name: "default table has the grid style",
			html: `<table><tr><td>a</td></tr></table>`,
			want: []string{`<w:tblStyle w:val="TableGrid"/>`},
		},
		{
			name: "border=0 table is plain",
			html: `<table border="0"><tr><td>a</td></tr></table>`,
			want: []string{`<w:tblStyle w:val="TablePlain"/>`},
		},
		{
			name: "letter-spacing in points, pixels and a negative value",
			html: `<p><span style="letter-spacing: 2pt">a</span><span style="letter-spacing: 2px">b</span><span style="letter-spacing: -0.5pt">c</span></p>`,
			want: []string{`<w:spacing w:val="40"/></w:rPr><w:t>a<`, `<w:spacing w:val="30"/></w:rPr><w:t>b<`, `<w:spacing w:val="-10"/></w:rPr><w:t>c<`},
		},
		{
			// em uses the font size of the element that declares it, in
			// whatever order the declarations come, and children inherit
			// the result.
			name: "letter-spacing in em",
			html: `<p style="letter-spacing: 0.1em; font-size: 20pt">a<span style="font-size: 10pt">b</span></p>`,
			want: []string{`<w:spacing w:val="40"/><w:sz w:val="40"/><w:szCs w:val="40"/></w:rPr><w:t>a<`,
				`<w:spacing w:val="40"/><w:sz w:val="20"/><w:szCs w:val="20"/></w:rPr><w:t>b<`},
		},
		{
			name: "nested letter-spacing: normal",
			html: `<p style="letter-spacing: 2pt">a<span style="letter-spacing: normal">b</span></p>`,
			want: []string{`<w:spacing w:val="40"/></w:rPr><w:t>a<`, `<w:r><w:t>b<`},
		},
		{
			name: "break-inside: avoid keeps a paragraph's lines together",
			html: `<p style="break-inside: avoid">a</p><p style="page-break-inside: avoid">b</p><p>c</p>`,
			want: []string{`<w:keepLines/></w:pPr><w:r><w:t>a<`, `<w:keepLines/></w:pPr><w:r><w:t>b<`, `<w:p><w:r><w:t>c<`},
		},
		{
			name: "break-inside: avoid on a block reaches its paragraphs",
			html: `<div style="break-inside: avoid"><p>a</p><h2>b</h2></div>`,
			want: []string{`<w:keepLines/></w:pPr><w:r><w:t>a<`, `<w:keepLines/></w:pPr><w:r><w:t>b<`},
		},
		{
			name: "break-after: avoid keeps a paragraph with the next",
			html: `<p style="break-after: avoid">a</p><p>b</p><h2 style="page-break-after: avoid">c</h2><p>d</p>`,
			want: []string{`<w:keepNext/></w:pPr><w:r><w:t>a<`, `<w:p><w:r><w:t>b<`,
				`<w:pStyle w:val="Heading2"/><w:keepNext/></w:pPr><w:r><w:t>c<`},
		},
		{
			name: "break-after: avoid on a block keeps only its last paragraph with the next",
			html: `<div style="break-after: avoid"><p>a</p><p>b</p></div><p>c</p>`,
			want: []string{`<w:p><w:r><w:t>a<`, `<w:keepNext/></w:pPr><w:r><w:t>b<`},
		},
		{
			name: "break-before: avoid keeps the paragraph before with it",
			html: `<p>a</p><p style="break-before: avoid">b</p>`,
			want: []string{`<w:keepNext/></w:pPr><w:r><w:t>a<`, `<w:p><w:r><w:t>b<`},
		},
		{
			name: "break-inside: avoid on a table row",
			html: `<table><tr style="break-inside: avoid"><td>a</td></tr><tr><td>b</td></tr></table>`,
			want: []string{`<w:tr><w:trPr><w:cantSplit/></w:trPr><w:tc>`, `<w:tr><w:tc>`},
		},
		{
			name: "height on a row",
			html: `<table><tr style="height: 30pt"><td>a</td></tr><tr height="40"><td>b</td></tr></table>`,
			// Less the 2pt above and below of the table style's cell margins.
			want: []string{`<w:trPr><w:trHeight w:val="520" w:hRule="atLeast"/></w:trPr><w:tc>`,
				`<w:trPr><w:trHeight w:val="520" w:hRule="atLeast"/></w:trPr><w:tc>`},
		},
		{
			// Word's height leaves out what CSS includes: the padding, and half
			// of the borders above and below.
			name: "height on a row with padding and borders",
			html: `<table style="border-collapse: collapse"><tr style="height: 40pt"><td style="padding: 10pt 4pt 6pt; border: 2pt solid #000">a</td><td style="padding: 0">b</td></tr></table>`,
			want: []string{`<w:trHeight w:val="440" w:hRule="atLeast"/>`},
		},
		{
			name: "the largest height on the cells of a row, and the row's own",
			html: `<table><tr><td style="height: 20pt">a</td><td height="40">b</td></tr>` +
				`<tr style="height: 10pt"><td style="height: 2em">c</td></tr></table>`,
			want: []string{`<w:trHeight w:val="520" w:hRule="atLeast"/>`, `<w:trHeight w:val="360" w:hRule="atLeast"/>`},
		},
		{
			name:    "a cell spanning rows does not set their height",
			html:    `<table><tr><td rowspan="2" style="height: 100pt">a</td><td>b</td></tr><tr><td>c</td></tr></table>`,
			wantNot: []string{`<w:trHeight`},
		},
		{
			name:    "a percentage height is ignored",
			html:    `<table><tr style="height: 50%"><td style="height: 10%">a</td></tr></table>`,
			wantNot: []string{`<w:trHeight`},
		},
		{
			name: "a header row with a height and kept whole",
			html: `<table><thead><tr style="height: 30pt; break-inside: avoid"><th>h</th></tr></thead><tr><td>d</td></tr></table>`,
			want: []string{`<w:trPr><w:cantSplit/><w:trHeight w:val="520" w:hRule="atLeast"/><w:tblHeader/></w:trPr>`},
		},
		{
			name:    "cells without borders by a rule on td give a plain table",
			html:    `<style>td { border: none }</style><table><tr><td>a</td><td>b</td></tr></table>`,
			want:    []string{`<w:tblStyle w:val="TablePlain"/>`},
			wantNot: []string{`<w:tcBorders>`},
		},
		{
			name: "cells without borders by inline styles give a plain table",
			html: `<table><tr><td style="border: none">a</td><td style="border-style: none">b</td></tr></table>`,
			want: []string{`<w:tblStyle w:val="TablePlain"/>`},
		},
		{
			name: "cells with border 0 give a plain table",
			html: `<style>td { border: 0 }</style><table><tr><td>a</td></tr></table>`,
			want: []string{`<w:tblStyle w:val="TablePlain"/>`},
		},
		{
			name: "cells with border-width 0 give a plain table",
			html: `<style>td { border-width: 0 }</style><table><tr><td>a</td></tr></table>`,
			want: []string{`<w:tblStyle w:val="TablePlain"/>`},
		},
		{
			name: "a rule that takes away a general border gives a plain table",
			html: `<style>td { border: 1px solid #000 } .sign td { border: none }</style>` +
				`<table class="sign"><tr><td>For the client</td><td>For the supplier</td></tr></table>`,
			want:    []string{`<w:tblStyle w:val="TablePlain"/>`},
			wantNot: []string{`<w:tcBorders>`},
		},
		{
			name: "a cell without borders in a grid hides the grid around it",
			html: `<table><tr><td style="border: none">a</td><td>b</td></tr></table>`,
			want: []string{
				`<w:tblStyle w:val="TableGrid"/>`,
				`<w:tcBorders><w:top w:val="nil"/><w:left w:val="nil"/><w:bottom w:val="nil"/><w:right w:val="nil"/></w:tcBorders></w:tcPr><w:p><w:r><w:t>a<`,
			},
			wantNot: []string{`</w:tcBorders></w:tcPr><w:p><w:r><w:t>b<`},
		},
		{
			name: "one side without a border in a grid",
			html: `<table><tr><td style="border-bottom: 0">a</td></tr></table>`,
			want: []string{`<w:tblStyle w:val="TableGrid"/>`, `<w:tcBorders><w:bottom w:val="nil"/></w:tcBorders>`},
		},
		{
			name: "border-inline-start on a quote",
			html: `<blockquote style="border-inline-start: 2pt solid #cccccc"><p>q</p></blockquote>`,
			want: []string{`<w:pBdr><w:left w:val="single" w:sz="16" w:space="0" w:color="CCCCCC"/></w:pBdr><w:ind w:left="760"/>`},
		},
		{
			// Paragraph borders are physical; the indent that makes room
			// for one is on the start side.
			name: "border-inline-start on a right-to-left quote",
			html: `<blockquote dir="rtl" style="border-inline-start: 2pt solid #cccccc"><p>q</p></blockquote>`,
			want: []string{`<w:pBdr><w:right w:val="single" w:sz="16" w:space="0" w:color="CCCCCC"/></w:pBdr><w:bidi/><w:ind w:left="760"/>`},
		},
		{
			name: "border-inline and border-block with their parts",
			html: `<div style="border-inline-width: 1pt 3pt; border-inline-style: solid; border-block-start: 1pt dashed #ff0000">a</div>`,
			want: []string{`<w:pBdr><w:top w:val="dashed" w:sz="8" w:space="0" w:color="FF0000"/><w:left w:val="single" w:sz="8" w:space="0" w:color="auto"/>` +
				`<w:right w:val="single" w:sz="24" w:space="0" w:color="auto"/></w:pBdr>`},
		},
		{
			name: "border-inline-start on a box in both directions",
			html: `<div style="border-inline-start: 2pt solid #ff0000"><p>a</p><p>b</p></div>` +
				`<div dir="rtl" style="border-inline-start: 2pt solid #0000ff"><p>c</p><p>d</p></div>`,
			want: []string{`<w:tcBorders><w:left w:val="single" w:sz="16" w:space="0" w:color="FF0000"/></w:tcBorders>`,
				`<w:bidiVisual/>`, `<w:tcBorders><w:left w:val="single" w:sz="16" w:space="0" w:color="0000FF"/></w:tcBorders>`},
		},
		{
			name: "border-inline-end on a table cell",
			html: `<table><tr><td style="border-inline-end: 1pt solid #000">a</td></tr></table>`,
			want: []string{`<w:tcBorders><w:right w:val="single" w:sz="8" w:space="0" w:color="000000"/></w:tcBorders>`},
		},
		{
			// In a right-to-left table Word reads the left and right borders
			// as start and end, so they are mirrored in the file. Cell margins
			// stay on their side of the page.
			name: "a right-to-left table",
			html: `<table dir="rtl" align="right"><tr><td style="border-left: 3pt solid #ff0000; border-right: 1pt solid #0000ff; padding-inline-start: 20pt">First</td><td>Second</td></tr></table>`,
			want: []string{`<w:tblStyle w:val="TablePlain"/><w:bidiVisual/><w:tblW w:w="0" w:type="auto"/><w:jc w:val="left"/>`,
				`<w:tcBorders><w:left w:val="single" w:sz="8" w:space="0" w:color="0000FF"/><w:right w:val="single" w:sz="24" w:space="0" w:color="FF0000"/></w:tcBorders>`,
				`<w:tcMar><w:right w:w="400" w:type="dxa"/></w:tcMar>`,
				`First`, `Second`},
		},
		{
			name: "a table takes its direction from html",
			html: `<html dir="rtl"><body><table><tr><td>a</td></tr></table></body></html>`,
			want: []string{`<w:bidiVisual/>`},
		},
		{
			name:    "a right-to-left cell does not turn its table",
			html:    `<table><tr><td dir="rtl">a</td></tr></table>`,
			want:    []string{`<w:bidi/>`},
			wantNot: []string{`<w:bidiVisual/>`},
		},
		{
			name: "a nested table takes its own direction",
			html: `<table dir="rtl"><tr><td><table dir="ltr"><tr><td>in</td></tr></table></td></tr></table>`,
			want: []string{`<w:bidiVisual/>`, `<w:tbl><w:tblPr><w:tblStyle w:val="TableGrid"/><w:tblW `},
		},
		{
			name: "merged cells in a right-to-left table",
			html: `<table dir="rtl"><tr><td colspan="2">a</td></tr><tr><td>b</td><td>c</td></tr></table>`,
			want: []string{`<w:bidiVisual/>`, `<w:gridSpan w:val="2"/>`, `>a<`, `>b<`, `>c<`},
		},
		{
			name: "css cell borders",
			html: `<table><tr><td style="border-bottom: 1px solid #ff0000">a</td></tr></table>`,
			want: []string{`<w:tblStyle w:val="TablePlain"/>`, `<w:tcBorders><w:bottom w:val="single" w:sz="6" w:space="0" w:color="FF0000"/></w:tcBorders>`},
		},
		{
			// Word lets a cell border replace the table's on the same edge.
			name: "table frame survives thinner cell borders on its edge",
			html: `<table style="border: 2px solid #000"><tr><td style="border-bottom: 1px solid #ccc">a</td></tr>` +
				`<tr><td style="border-bottom: 1px solid #ccc">b</td></tr></table>`,
			want: []string{
				`<w:tcBorders><w:bottom w:val="single" w:sz="6" w:space="0" w:color="CCCCCC"/></w:tcBorders>`,
				`<w:tcBorders><w:bottom w:val="single" w:sz="12" w:space="0" w:color="000000"/></w:tcBorders>`,
			},
		},
		{
			name:    "a wider cell border on the table's edge is kept",
			html:    `<table style="border: 1px solid #000"><tr><td style="border-bottom: 4px solid #f00">a</td></tr></table>`,
			want:    []string{`<w:tcBorders><w:bottom w:val="single" w:sz="24" w:space="0" w:color="FF0000"/></w:tcBorders>`},
			wantNot: []string{`<w:tcBorders><w:bottom w:val="single" w:sz="6"`},
		},
		{
			name: "text after a table is set off from it",
			html: `<table><tr><td>a</td></tr></table><p>after</p><p style="line-height: 2">next</p>` +
				`<table><tr><td>b</td></tr></table><p style="line-height: 2">spaced</p>`,
			want: []string{
				`</w:tbl><w:p><w:pPr><w:spacing w:before="160"/></w:pPr>`, `>after<`,
				`<w:spacing w:line="393" w:lineRule="auto"/>`, `>next<`,
				`</w:tbl><w:p><w:pPr><w:spacing w:before="160" w:line="393" w:lineRule="auto"/>`, `>spaced<`,
			},
		},
		{
			// Word shades the space between two shaded paragraphs, so the
			// grid's gap needs an unshaded paragraph to show.
			name: "shaded cards with a gap between them stay apart",
			html: `<div style="display:grid; gap:10px"><div style="background:#ccddee"><b>A</b><div>a</div></div>` +
				`<div style="background:#ccddee"><b>B</b><div>b</div></div></div>`,
			want: []string{`>a<`, `<w:p><w:pPr><w:spacing w:before="0" w:after="0" w:line="20" w:lineRule="exact"/>`,
				`<w:shd w:val="clear" w:color="auto" w:fill="CCDDEE"/>`, `>B<`},
		},
		{
			name: "shaded paragraphs keep their default margins apart",
			html: `<p style="background:#ccddee">A</p><p style="background:#eeddcc">B</p>`,
			want: []string{`>A<`, `w:line="20" w:lineRule="exact"`, `>B<`},
		},
		{
			name:    "shaded blocks with no space between them touch, as in a browser",
			html:    `<div style="background:#ccddee">A</div><div style="background:#eeddcc">B</div><p style="background:#ccddee;margin:0">C</p>`,
			wantNot: []string{`w:lineRule="exact"`},
		},
		{
			name:    "paragraphs sharing their parent's shading are not split",
			html:    `<div style="background:#ccddee"><p>A</p><p>B</p></div>`,
			wantNot: []string{`w:lineRule="exact"`},
		},
		{
			name: "link colour inherit takes the parent's colour",
			html: `<p style="color:#336699">See <a href="https://example.com/" style="color:inherit">x</a></p>`,
			want: []string{`<w:rStyle w:val="Hyperlink"/>`, `<w:color w:val="336699"/>`, `<w:t>x</w:t>`},
		},
		{
			name: "link colour inherit with no colour around it is automatic",
			html: `<p>See <a href="https://example.com/" style="color:inherit; text-decoration:none">x</a></p>`,
			want: []string{`<w:rStyle w:val="Hyperlink"/>`, `<w:color w:val="auto"/>`, `<w:u w:val="none"/>`, `<w:t>x</w:t>`},
		},
		{
			name: "link colour inherit finds a body colour moved to the defaults",
			html: `<body style="color:#222222"><p><a href="https://example.com/" style="color:inherit">x</a></p></body>`,
			want: []string{`<w:rStyle w:val="Hyperlink"/>`, `<w:color w:val="222222"/>`, `<w:t>x</w:t>`},
		},
		{
			name:    "link colour revert keeps the link style's colour",
			html:    `<p style="color:#336699"><a href="https://example.com/" style="color:revert">x</a></p>`,
			wantNot: []string{`<w:color`},
		},
		{
			name:    "a heading after a table keeps its style's space",
			html:    `<table><tr><td>a</td></tr></table><h2>Next</h2>`,
			want:    []string{`</w:tbl><w:p><w:pPr><w:pStyle w:val="Heading2"/>`},
			wantNot: []string{`w:before="160"`},
		},
		{
			name: "inline css",
			html: `<p style="text-align:center"><span style="color:#f00;font-weight:bold;font-size:18pt;background-color:yellow">x</span></p>`,
			want: []string{`<w:jc w:val="center"/>`, `<w:b/><w:bCs/><w:color w:val="FF0000"/><w:sz w:val="36"/><w:szCs w:val="36"/><w:shd w:val="clear" w:color="auto" w:fill="FFFF00"/>`},
		},
		{
			name: "explicit normal weight inside bold",
			html: `<b>a<span style="font-weight:normal">b</span></b>`,
			want: []string{`<w:b/><w:bCs/></w:rPr><w:t>a</w:t>`, `<w:b w:val="0"/><w:bCs w:val="0"/></w:rPr><w:t>b</w:t>`},
		},
		{
			name: "inline code and code block",
			html: `<p><code>x</code></p><pre>y</pre>`,
			want: []string{`<w:rStyle w:val="VerbatimChar"/>`, `<w:pStyle w:val="SourceCode"/></w:pPr><w:r><w:t>y</w:t>`},
		},
		{
			name: "page break",
			html: `<p>a</p><p style="page-break-before:always">b</p><div style="break-after:page">c</div><p>d</p>`,
			want: []string{`<w:pageBreakBefore/></w:pPr><w:r><w:t>b</w:t>`, `<w:pageBreakBefore/></w:pPr><w:r><w:t>d</w:t>`},
		},
		{
			name: "rtl",
			html: `<p dir="rtl">x</p>`,
			want: []string{`<w:bidi/>`, `<w:rtl/>`},
		},
		{
			name: "text needing preserved space",
			html: `<p>a <b>b</b></p>`,
			want: []string{`<w:t xml:space="preserve">a </w:t>`},
		},
		{
			name: "data uri image",
			html: `<img width="10" height="20" alt="dot &amp; &quot;co&quot;" src="` + pngDataURI + `">`,
			want: []string{`<wp:extent cx="95250" cy="190500"/>`, `descr="dot &amp; &quot;co&quot;"`, `r:embed="rId3"`},
		},
		{
			name: "image keeps aspect ratio and fits the page",
			html: `<img width="5000" src="` + pngDataURI + `">`,
			want: []string{`<wp:extent cx="5731510" cy="5731510"/>`},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := body(t, tt.html, nil)
			rest := got
			for _, w := range tt.want {
				i := strings.Index(rest, w)
				if i < 0 {
					t.Fatalf("missing (or out of order) %q in:\n%s", w, got)
				}
				rest = rest[i+len(w):]
			}
			for _, w := range tt.wantNot {
				if strings.Contains(got, w) {
					t.Fatalf("unexpected %q in:\n%s", w, got)
				}
			}
		})
	}
}

const pngDataURI = "data:image/png;base64,iVBORw0KGgoAAAANSUhEUgAAAAUAAAAFCAYAAACNbyblAAAAHElEQVQI12P4//8/w38GIAXDIBKE0DHxgljNBAAO9TXL0Y4OHwAAAABJRU5ErkJggg=="

func TestCSSModes(t *testing.T) {
	const html = `<style>p { color: #00ff00 }</style><p style="font-style: italic">x</p>`
	all := body(t, html, &Options{CSS: CSSAll})
	if !strings.Contains(all, `w:val="00FF00"`) || !strings.Contains(all, `<w:i/>`) {
		t.Errorf("CSSAll should apply both sources: %s", all)
	}
	inline := body(t, html, &Options{CSS: CSSInlineOnly})
	if strings.Contains(inline, `w:val="00FF00"`) || !strings.Contains(inline, `<w:i/>`) {
		t.Errorf("CSSInlineOnly should apply only the style attribute: %s", inline)
	}
	none := body(t, html, &Options{CSS: CSSNone})
	if strings.Contains(none, `w:val="00FF00"`) || strings.Contains(none, `<w:i/>`) {
		t.Errorf("CSSNone should apply no CSS: %s", none)
	}
}

func TestCSSVariables(t *testing.T) {
	tests := []struct {
		name    string
		html    string
		want    []string
		wantNot []string
	}{
		{
			name: "defined on root, used in a rule",
			html: `<style>:root{--navy:#1a2b4c} h2{color:var(--navy)}</style><h2>x</h2>`,
			want: []string{`<w:color w:val="1A2B4C"/>`},
		},
		{
			name: "inherited from an ancestor",
			html: `<div style="--c:#00ff00"><section><p style="color:var(--c)">x</p></section></div>`,
			want: []string{`<w:color w:val="00FF00"/>`},
		},
		{
			name: "redefined on a descendant",
			html: `<style>:root{--c:#ff0000} .in{--c:#0000ff} p{color:var(--c)}</style><p>a</p><div class="in"><p>b</p></div>`,
			want: []string{`<w:color w:val="FF0000"/></w:rPr><w:t>a</w:t>`, `<w:color w:val="0000FF"/></w:rPr><w:t>b</w:t>`},
		},
		{
			name: "custom properties follow specificity",
			html: `<style>#x{--c:#00ff00} p{--c:#ff0000} p{color:var(--c)}</style><p id="x">x</p>`,
			want: []string{`<w:color w:val="00FF00"/>`},
		},
		{
			// Per the spec a variable's value is resolved where it is defined,
			// and descendants inherit the result.
			name: "resolved where defined",
			html: `<div style="--base:#ff0000; --text:var(--base)"><p style="--base:#0000ff; color:var(--text)">x</p></div>`,
			want: []string{`<w:color w:val="FF0000"/>`},
		},
		{
			name: "fallback when undefined",
			html: `<p style="color:var(--nope, #123456)">x</p>`,
			want: []string{`<w:color w:val="123456"/>`},
		},
		{
			name: "in a shorthand and a background",
			html: `<style>:root{--bg:#eef6ff;--f:"Georgia", serif} p{background:var(--bg);font:italic 12pt var(--f)}</style><p>x</p>`,
			want: []string{`w:fill="EEF6FF"`, `w:ascii="Georgia"`, `<w:i/>`},
		},
		{
			// The case found in model output: the print rule must win, otherwise
			// the screen rule's white text lands on a white page.
			name: "important print rule with a variable beats the screen rule",
			html: `<style>:root{--primary:#0f4c81} th{background:var(--primary);color:#ffffff}
				@media print{th{background:#ffffff !important;color:var(--primary) !important}}</style>
				<table><tr><th>Phase</th></tr></table>`,
			want:    []string{`<w:color w:val="0F4C81"/>`},
			wantNot: []string{`<w:color w:val="FFFFFF"/>`},
		},
		{
			name: "cyclic variables are invalid and use the fallback",
			html: `<p style="--a:var(--b);--b:var(--a);color:var(--a, #654321)">x</p>`,
			want: []string{`<w:color w:val="654321"/>`},
		},
		{
			name:    "a variable that is invalid on a descendant hides the inherited one",
			html:    `<div style="--c:#ff0000"><p style="--c:var(--nope);color:var(--c, #00aa00)">x</p></div>`,
			want:    []string{`<w:color w:val="00AA00"/>`},
			wantNot: []string{`FF0000`},
		},
		{
			// The spec says such a declaration makes the property "unset". The
			// converter does not implement unset for any property yet, so the
			// declaration is dropped and the earlier one stays.
			name: "undefined variable without fallback drops the declaration",
			html: `<style>p{color:#00ff00} p{color:var(--nope)}</style><p>x</p>`,
			want: []string{`<w:color w:val="00FF00"/>`},
		},
		{
			name:    "ignored when CSS is off",
			html:    `<p style="--c:#ff0000;color:var(--c)">x</p>`,
			wantNot: []string{`FF0000`},
		},
	}
	for _, tt := range tests {
		var opts *Options
		if tt.name == "ignored when CSS is off" {
			opts = &Options{CSS: CSSNone}
		}
		got := body(t, tt.html, opts)
		pos := 0
		for _, w := range tt.want {
			i := strings.Index(got[pos:], w)
			if i < 0 {
				t.Errorf("%s: missing %s (in order) in\n%s", tt.name, w, got)
				break
			}
			pos += i + len(w)
		}
		for _, w := range tt.wantNot {
			if strings.Contains(got, w) {
				t.Errorf("%s: unexpected %s in\n%s", tt.name, w, got)
			}
		}
	}
}

func TestBackgrounds(t *testing.T) {
	tests := []struct {
		name     string
		html     string
		want     []string // in order
		wantNot  []string
		wantWarn string // substring of a warning, if one is expected
	}{
		{
			name: "gradient banner becomes its average colour",
			html: `<header style="background:linear-gradient(135deg,#000000,#0000fe);color:#fff"><h1>Title</h1></header>`,
			want: []string{`w:fill="00007F"`, `<w:color w:val="FFFFFF"/>`},
		},
		{
			name: "gradient as background-image",
			html: `<div style="background-image:linear-gradient(#ff0000,#ff0000)">x</div>`,
			want: []string{`w:fill="FF0000"`},
		},
		{
			name: "gradient layer is painted over the background colour",
			html: `<div style="background:#ffffff linear-gradient(#000000,#000000);color:#fff">x</div>`,
			want: []string{`w:fill="000000"`, `<w:color w:val="FFFFFF"/>`},
		},
		{
			name: "image layers fall back to the colour",
			html: `<div style="background:url(x.png) #123456">x</div>`,
			want: []string{`w:fill="123456"`},
		},
		{
			name: "translucent block background is blended over its parent's",
			html: `<div style="background:#000000;color:#fff"><div style="background:rgba(255,255,255,0.2)">x</div></div>`,
			want: []string{`w:fill="333333"`, `<w:color w:val="FFFFFF"/>`},
		},
		{
			name: "translucent inline background is blended over its parent's",
			html: `<div style="background:#000000;color:#fff">a <span style="background:rgba(255,255,255,.5)">b</span></div>`,
			want: []string{`w:fill="000000"`, `w:fill="808080"`},
		},
		{
			name:    "translucent text is blended over the background",
			html:    `<div style="background:#000000"><p style="color:rgba(255,255,255,.5)">x</p></div>`,
			want:    []string{`<w:color w:val="808080"/>`},
			wantNot: []string{`FFFFFF`},
		},
		{
			name: "light text on a coloured table row is kept",
			html: `<table><tr style="background:#000000"><td style="color:#fff">x</td></tr></table>`,
			want: []string{`<w:color w:val="FFFFFF"/>`},
		},
		{
			name:     "white text with nothing drawn behind it loses its colour",
			html:     `<p style="color:#ffffff">x</p>`,
			wantNot:  []string{`<w:color`},
			wantWarn: "FFFFFF",
		},
		{
			name:     "dark text on a dark background loses its colour",
			html:     `<div style="background:#000000"><p style="color:#111111">x</p></div>`,
			want:     []string{`w:fill="000000"`},
			wantNot:  []string{`<w:color`},
			wantWarn: "111111",
		},
		{
			name: "low but readable contrast is left alone",
			html: `<p style="color:#999999">x</p>`,
			want: []string{`<w:color w:val="999999"/>`},
		},
		{
			// A background drawn only behind a run counts for that run.
			name: "white text on a shaded run is kept",
			html: `<p><span style="background:#000;color:#fff">x</span></p>`,
			want: []string{`<w:color w:val="FFFFFF"/>`, `w:fill="000000"`},
		},
	}
	for _, tt := range tests {
		var warnings []string
		got := body(t, tt.html, &Options{Warn: func(w Warning) { warnings = append(warnings, w.String()) }})
		pos := 0
		for _, w := range tt.want {
			i := strings.Index(got[pos:], w)
			if i < 0 {
				t.Errorf("%s: missing %s (in order) in\n%s", tt.name, w, got)
				break
			}
			pos += i + len(w)
		}
		for _, w := range tt.wantNot {
			if strings.Contains(got, w) {
				t.Errorf("%s: unexpected %s in\n%s", tt.name, w, got)
			}
		}
		all := strings.Join(warnings, "\n")
		if tt.wantWarn != "" && !strings.Contains(all, tt.wantWarn) {
			t.Errorf("%s: no warning mentioning %s; got %q", tt.name, tt.wantWarn, warnings)
		}
		if tt.wantWarn == "" && strings.Contains(all, "invisible") {
			t.Errorf("%s: unexpected warning %q", tt.name, warnings)
		}
	}
}

// Boxes with a border, or with a background and padding, draw as paragraph
// borders. Every paragraph in a box carries the same borders and indents, so
// Word draws the box once around all of them.
func TestBoxes(t *testing.T) {
	const callout = `<w:pBdr>` +
		`<w:top w:val="single" w:sz="2" w:space="9" w:color="F0FDFA"/>` +
		`<w:left w:val="single" w:sz="24" w:space="12" w:color="0F766E"/>` +
		`<w:bottom w:val="single" w:sz="2" w:space="9" w:color="F0FDFA"/>` +
		`<w:right w:val="single" w:sz="2" w:space="12" w:color="F0FDFA"/>` +
		`</w:pBdr><w:shd w:val="clear" w:color="auto" w:fill="F0FDFA"/><w:ind w:left="300" w:right="245"/>`
	tests := []struct {
		name    string
		html    string
		want    []string // in order
		wantNot []string
		pBdr    int // number of bordered paragraphs
	}{
		{
			// One paragraph keeps paragraph borders. Padding on a side with
			// no border becomes a border in the background colour, so the
			// shading reaches the padding edge.
			name: "callout with a left rule, padding and a background",
			html: `<div style="border-left:4px solid #0f766e;padding:12px 16px;background:#f0fdfa;border-radius:8px">One</div>`,
			want: []string{`<w:pPr>` + callout + `</w:pPr>`, `One`},
			pBdr: 1,
		},
		{
			// More than one paragraph: a one-cell table, which every reader
			// draws as one box.
			name: "a box of several paragraphs is a one-cell table",
			html: `<div style="border-left:4px solid #0f766e;padding:12px 16px;background:#f0fdfa;border-radius:8px"><p>One</p><p>Two</p></div>`,
			want: []string{`<w:tblW w:w="9026" w:type="dxa"/>`, `<w:tblLayout w:type="fixed"/>`,
				`<w:tcPr><w:tcW w:w="9026" w:type="dxa"/><w:tcBorders><w:left w:val="single" w:sz="24" w:space="0" w:color="0F766E"/></w:tcBorders>` +
					`<w:shd w:val="clear" w:color="auto" w:fill="F0FDFA"/>` +
					`<w:tcMar><w:top w:w="180" w:type="dxa"/><w:left w:w="240" w:type="dxa"/><w:bottom w:w="180" w:type="dxa"/><w:right w:w="240" w:type="dxa"/></w:tcMar></w:tcPr>`,
				`<w:p><w:r><w:t>One</w:t></w:r></w:p>`, `<w:p><w:r><w:t>Two</w:t></w:r></w:p></w:tc>`},
			wantNot: []string{`<w:pPr><w:shd`},
		},
		{
			name:    "heading underline with padding",
			html:    `<h2 style="border-bottom:2px solid #333;padding-bottom:8px">Title</h2>`,
			want:    []string{`<w:pStyle w:val="Heading2"/><w:pBdr><w:bottom w:val="single" w:sz="12" w:space="6" w:color="333333"/></w:pBdr></w:pPr>`},
			wantNot: []string{`<w:ind`},
			pBdr:    1,
		},
		{
			name: "bordered box without a background",
			html: `<div style="border:1px solid #ccc;padding:12px 16px">x</div>`,
			want: []string{`<w:pBdr><w:top w:val="single" w:sz="6" w:space="9" w:color="CCCCCC"/>` +
				`<w:left w:val="single" w:sz="6" w:space="12" w:color="CCCCCC"/>` +
				`<w:bottom w:val="single" w:sz="6" w:space="9" w:color="CCCCCC"/>` +
				`<w:right w:val="single" w:sz="6" w:space="12" w:color="CCCCCC"/></w:pBdr>` +
				`<w:ind w:left="255" w:right="255"/>`},
			wantNot: []string{`<w:shd`},
			pBdr:    1,
		},
		{
			// Word cannot put a border more than 31pt from the text.
			name: "large padding is capped",
			html: `<div style="border:1px solid #000;padding:60px">x</div>`,
			want: []string{`w:space="31"`, `<w:ind w:left="635" w:right="635"/>`},
			pBdr: 1,
		},
		{
			name:    "padding with nothing drawn is ignored",
			html:    `<div style="padding:20px">x</div><div style="padding:20px;background:#fff">y</div>`,
			wantNot: []string{`<w:ind`},
		},
		{
			name:    "background without padding is shading only",
			html:    `<div style="background:#eeeeee">x</div>`,
			want:    []string{`w:fill="EEEEEE"`},
			wantNot: []string{`<w:ind`},
		},
		{
			name: "nested box sits inside the outer one",
			html: `<div style="border:1px solid #000;padding:8px"><p>outer</p>` +
				`<div style="border-left:3px solid #f00;padding-left:8px"><p>inner</p></div><p>after</p></div>`,
			want: []string{
				`<w:tcMar><w:top w:w="120" w:type="dxa"/>`, `outer`,
				`<w:pBdr><w:left w:val="single" w:sz="18" w:space="6" w:color="FF0000"/></w:pBdr><w:ind w:left="165"/>`, `inner`,
				`after`, `</w:tc>`,
			},
			pBdr: 1,
		},
		{
			name: "cards in a grid row are boxes",
			html: `<div style="display:grid;grid-template-columns:1fr 1fr"><div style="border:1px solid #000;padding:8px">A</div><div style="border:1px solid #000;padding:8px">B</div></div>`,
			pBdr: 2,
		},
		{
			// Word would draw adjacent boxes with identical borders as one.
			name: "sibling boxes stay apart",
			html: `<div style="border:1px solid #000"><p>a</p><p>b</p></div><div style="border:1px solid #000"><p>c</p></div><div style="border:1px solid #000">d</div>`,
			want: []string{`<w:tbl>`, `>a<`, `>b<`, `</w:tbl>`, `w:color="000000"`, `>c<`, `w:color="000001"`, `>d<`},
			pBdr: 2,
		},
		{
			name: "list items with a rule under each keep every rule",
			html: `<ul><li style="border-bottom:1px solid #ddd">a</li><li style="border-bottom:1px solid #ddd">b</li><li style="border-bottom:1px solid #ddd">c</li></ul>`,
			want: []string{`w:color="DDDDDD"`, `>a<`, `w:color="DDDDDC"`, `>b<`, `w:color="DDDDDD"`, `>c<`},
			pBdr: 3,
		},
		{
			name: "a list in a box is inside it",
			html: `<div style="border:1px solid #000"><p>a</p><ul><li>b</li></ul></div>`,
			want: []string{`<w:tbl>`, `>a<`, `<w:numPr>`, `>b<`, `</w:tc>`},
		},
		{
			name: "a table in a box is inside it",
			html: `<div style="border:1px solid #000;padding:8px"><table><tr><td>x</td></tr></table></div>`,
			want: []string{`<w:tbl>`, `<w:tcMar>`, `<w:tbl>`, `>x<`, `</w:tbl>`, `<w:spacing w:before="0" w:after="0" w:line="20" w:lineRule="exact"/>`, `</w:tc>`, `</w:tbl>`},
		},
		{
			// The KPI card: a section with its own top rule stays inside
			// the card.
			name: "a ruled section stays inside its card",
			html: `<div style="border:1px solid #e2e8f0;padding:15px 16px"><div>Website Visits</div><div>148,420</div>` +
				`<div style="border-top:1px solid #f1f5f9;padding-top:8px">Sep: 129,965</div></div>`,
			want: []string{`<w:tbl>`, `Website Visits`, `148,420`,
				`<w:pBdr><w:top w:val="single" w:sz="6" w:space="6" w:color="F1F5F9"/></w:pBdr>`, `Sep: 129,965`, `</w:tc>`},
			pBdr: 1,
		},
		{
			name: "a box with a width keeps it, centred by auto margins",
			html: `<div style="width:300px;margin:0 auto;border:1px solid #000;padding:8px"><p>a</p><p>b</p></div>`,
			want: []string{`<w:tblW w:w="4500" w:type="dxa"/><w:jc w:val="center"/>`, `<w:gridCol w:w="4500"/>`},
		},
		{
			// A rule under a section is a separator, not a box: it goes on
			// the section's last paragraph, and the section is no table.
			name: "a section with a rule under it",
			html: `<section style="border-bottom:1px solid #e2e8f0;padding-bottom:28px"><h2>Summary</h2><p>One</p><p>Two</p></section><p>Next</p>`,
			want: []string{`Summary`, `One`,
				`<w:pPr><w:pBdr><w:bottom w:val="single" w:sz="6" w:space="21" w:color="E2E8F0"/></w:pBdr></w:pPr><w:r><w:t>Two</w:t>`,
				`<w:p><w:r><w:t>Next</w:t>`},
			wantNot: []string{`<w:tbl>`},
			pBdr:    1,
		},
		{
			name: "rules above and below a section with a table in it",
			html: `<div style="border-top:2px solid #000;border-bottom:1px solid #ccc"><p>Intro</p><table><tr><td>x</td></tr></table></div>`,
			want: []string{`<w:top w:val="single" w:sz="12" w:space="0" w:color="000000"/></w:pBdr></w:pPr><w:r><w:t>Intro`,
				`</w:tbl>`, `<w:p><w:pPr><w:pBdr><w:bottom w:val="single" w:sz="6" w:space="0" w:color="CCCCCC"/></w:pBdr></w:pPr></w:p>`},
			pBdr: 2,
		},
		{
			// Cards built as list items without markers are boxes like any
			// other block, and their flex rows are laid out.
			name: "a card list item without a marker",
			html: `<ul style="list-style:none"><li style="display:flex;border:1px solid #eef2f7;padding:10px 12px">` +
				`<div style="display:flex;width:24px;background:#dcfce7">&#10003;</div><div><strong style="display:block">Efficiency</strong><p>Leads up.</p></div></li></ul>`,
			want:    []string{`<w:tbl>`, `<w:tcBorders>`, `w:fill="DCFCE7"`, `✓`, `Efficiency`, `Leads up.`, `</w:tc>`},
			wantNot: []string{`<w:numPr>`},
		},
		{
			// A page break inside a table is ignored, so it goes before it.
			name: "a page break before a box table",
			html: `<p>x</p><div style="page-break-before:always;border:1px solid #000"><p>a</p><p>b</p></div>`,
			want: []string{`>x<`, `<w:pageBreakBefore/>`, `<w:tbl>`, `>a<`},
		},
		{
			name:    "page borders and padding are not paragraph formatting",
			html:    `<html style="border:1px solid #000"><body style="border:2px solid #000;padding:40px;background:#eee"><p>x</p></body></html>`,
			wantNot: []string{`<w:ind`},
		},
		{
			name: "inline boxes stay inline",
			html: `<p>a <span style="border:1px solid #000;padding:2px">b</span></p>`,
		},
		{
			name:    "border style none draws nothing",
			html:    `<div style="border:none;padding:8px">x</div><div style="border:0 solid #000">y</div>`,
			wantNot: []string{`<w:ind`},
		},
	}
	for _, tt := range tests {
		var warnings []string
		got := body(t, tt.html, &Options{Warn: func(w Warning) { warnings = append(warnings, w.String()) }})
		pos := 0
		for _, w := range tt.want {
			i := strings.Index(got[pos:], w)
			if i < 0 {
				t.Errorf("%s: missing %s (in order) in\n%s", tt.name, w, got)
				break
			}
			pos += i + len(w)
		}
		for _, w := range tt.wantNot {
			if strings.Contains(got, w) {
				t.Errorf("%s: unexpected %s in\n%s", tt.name, w, got)
			}
		}
		if n := strings.Count(got, "<w:pBdr>"); n != tt.pBdr {
			t.Errorf("%s: %d bordered paragraphs, want %d, in\n%s", tt.name, n, tt.pBdr, got)
		}
		// Rounded corners and the like are dropped without a warning.
		if len(warnings) > 0 {
			t.Errorf("%s: unexpected warnings %q", tt.name, warnings)
		}
	}
}

// ::before and ::after content is text the reader sees: labels, bullets and
// checkboxes. Numbers made with counters are in numbers_test.go.
func TestGeneratedContent(t *testing.T) {
	tests := []struct {
		name     string
		html     string
		paras    []string
		want     []string // in document.xml, in order
		wantNot  []string
		wantWarn string
	}{
		{
			name:  "label before, styled as the pseudo-element",
			html:  `<style>.note::before{content:"Note: ";font-weight:bold}</style><p class="note">Read this.</p>`,
			paras: []string{"Note: Read this."},
			want:  []string{`<w:b/>`, `Note: `, `</w:r>`, `Read this.`},
		},
		{
			name:  "after, with the older one-colon syntax",
			html:  `<style>p:after{content:" \2713"}</style><p>Done</p>`,
			paras: []string{"Done ✓"},
		},
		{
			name:  "checkbox bullets on a list without markers",
			html:  `<style>ul.c{list-style:none} ul.c li::before{content:"\2610\00a0"}</style><ul class="c"><li>Buy</li><li>Sell</li></ul>`,
			paras: []string{"☐ Buy", "☐ Sell"},
		},
		{
			name:  "attribute values",
			html:  `<style>abbr::after{content:" (" attr(title) ")"}</style><p><abbr title="Application Programming Interface">API</abbr></p>`,
			paras: []string{"API (Application Programming Interface)"},
		},
		{
			name:  "quotes",
			html:  `<style>.q::before{content:open-quote} .q::after{content:close-quote}</style><p class="q">Hi</p>`,
			paras: []string{"“Hi”"},
		},
		{
			name:  "a positioned marker is kept apart from the text",
			html:  `<style>li::before{content:"▸";position:absolute;left:0} p::after{content:"*";position:absolute}</style><ul style="list-style:none"><li>Led</li></ul><p>Note</p>`,
			paras: []string{"▸ Led", "Note *"},
		},
		{
			name:  "a block pseudo-element is its own paragraph",
			html:  `<style>.card::before{content:"Header";display:block;font-weight:bold}</style><div class="card">Body</div>`,
			paras: []string{"Header", "Body"},
		},
		{
			name:  "decorations with empty content add nothing",
			html:  `<style>p::before{content:"";position:absolute;width:4px;background:red} p::after{color:red}</style><p>x</p>`,
			paras: []string{"x"},
		},
		{
			name:  "badge background",
			html:  `<style>.new::before{content:"NEW";background:#fde68a} </style><p class="new"> item</p>`,
			paras: []string{"NEW item"},
			want:  []string{`w:fill="FDE68A"`, `NEW`},
		},
		{
			name:     "images in content are reported",
			html:     `<style>p::before{content:url(icon.png) "x "}</style><p>y</p>`,
			paras:    []string{"x y"},
			wantWarn: "generated content",
		},
		{
			name:  "inline styles have no pseudo-elements",
			html:  `<p style="content:'no'">x</p>`,
			paras: []string{"x"},
		},
	}
	for _, tt := range tests {
		var warnings []string
		parts := convert(t, tt.html, &Options{Warn: func(w Warning) { warnings = append(warnings, w.String()) }})
		if got := paragraphs(t, tt.html); !reflect.DeepEqual(got, tt.paras) {
			t.Errorf("%s: paragraphs %q, want %q", tt.name, got, tt.paras)
		}
		doc := string(parts["word/document.xml"])
		pos := 0
		for _, w := range tt.want {
			i := strings.Index(doc[pos:], w)
			if i < 0 {
				t.Errorf("%s: missing %s (in order) in\n%s", tt.name, w, doc)
				break
			}
			pos += i + len(w)
		}
		all := strings.Join(warnings, "\n")
		if tt.wantWarn != "" && !strings.Contains(all, tt.wantWarn) {
			t.Errorf("%s: no warning mentioning %q; got %q", tt.name, tt.wantWarn, warnings)
		}
		if tt.wantWarn == "" && len(warnings) > 0 {
			t.Errorf("%s: unexpected warnings %q", tt.name, warnings)
		}
	}
}

// Nested boxes become nested tables up to a limit; deeper boxes use
// paragraph borders inside the innermost table. Neither squeezes the text
// below an inch.
func TestNestedBoxesKeepTextWidth(t *testing.T) {
	html := strings.Repeat(`<div style="border:2px solid #000;padding:30px">p`, 60) + strings.Repeat("</div>", 60)
	parts := convert(t, html, nil)
	checkPackage(t, parts)
	got := body(t, html, nil)
	if n := strings.Count(got, "<w:tbl>"); n != 5 {
		t.Errorf("%d nested tables, want 5", n)
	}
	if n := strings.Count(got, ">p<"); n != 60 {
		t.Errorf("%d paragraphs of text, want 60", n)
	}
	// The innermost cell is the narrowest; its content is its width less
	// the borders (2px each) and padding (30px each).
	cellW := 1 << 30
	for _, m := range regexp.MustCompile(`<w:tcW w:w="(\d+)"`).FindAllStringSubmatch(got, -1) {
		w, _ := strconv.Atoi(m[1])
		cellW = min(cellW, w)
	}
	inner := cellW - 2*(30+450)
	if inner < 1440 {
		t.Fatalf("innermost cell leaves %d twips for text", inner)
	}
	re := regexp.MustCompile(`<w:ind w:left="(\d+)" w:right="(\d+)"/>`)
	m := re.FindAllStringSubmatch(got, -1)
	if len(m) < 50 {
		t.Fatalf("found %d indented paragraphs, want at least 50", len(m))
	}
	for _, sm := range m {
		left, _ := strconv.Atoi(sm[1])
		right, _ := strconv.Atoi(sm[2])
		if inner-left-right < 1440 {
			t.Fatalf("left %d + right %d leaves less than an inch of %d", left, right, inner)
		}
	}
}

// A page background is not drawn, so light body text on a dark page would
// otherwise become the document's default colour on a white page.
func TestLightBodyTextOnDarkPage(t *testing.T) {
	var warnings []string
	parts := convert(t, `<body style="background:#111;color:#eeeeee"><p>x</p></body>`,
		&Options{Warn: func(w Warning) { warnings = append(warnings, w.String()) }})
	if styles := string(parts["word/styles.xml"]); strings.Contains(styles, "EEEEEE") {
		t.Errorf("light body colour should not become the default: %s", styles)
	}
	if len(warnings) == 0 {
		t.Error("expected a warning about the dropped body colour")
	}
}

// Flex and grid items are separate boxes in a browser even when the markup
// has no white space between them. Word has no such layout, so rows of short
// items become one line with tabs or spaces, and anything with block content
// becomes one block per item.
func TestFlexAndGrid(t *testing.T) {
	tests := []struct {
		name string
		html string
		want []string // paragraph texts
		xml  []string // substrings of the body XML, in order
	}{
		{
			name: "space-between pair is split by a right tab",
			html: `<div style="display:flex;justify-content:space-between"><span>Senior Engineer</span><span>2020 – Present</span></div>`,
			want: []string{"Senior Engineer \t2020 – Present"},
			xml:  []string{`<w:tabs><w:tab w:val="right" w:pos="9026"/></w:tabs>`},
		},
		{
			// When the left item is too long for the right one to start
			// after it, Word gives the tab no width; the space keeps the
			// two items apart.
			name: "a space before the tab keeps a long row apart",
			html: `<div style="display:flex;justify-content:space-between"><span>BOARD &amp; LEADERSHIP BRIEFING FOR THE QUARTER ENDING</span><span>PERIOD ENDING SEPTEMBER 30, 2026</span></div>`,
			want: []string{"BOARD & LEADERSHIP BRIEFING FOR THE QUARTER ENDING \tPERIOD ENDING SEPTEMBER 30, 2026"},
			xml:  []string{`<w:t xml:space="preserve">BOARD &amp; LEADERSHIP BRIEFING FOR THE QUARTER ENDING </w:t></w:r><w:r><w:tab/>`},
		},
		{
			name: "white space between items does not count",
			html: "<div style='display:flex;justify-content:space-between'>\n  <span>L</span>\n  <span>R</span>\n</div>",
			want: []string{"L \tR"},
		},
		{
			name: "three spaced items get centre and right stops",
			html: `<div style="display:flex;justify-content:space-between"><b>a</b><b>b</b><b>c</b></div>`,
			want: []string{"a \tb \tc"},
			xml:  []string{`<w:tab w:val="center" w:pos="4513"/><w:tab w:val="right" w:pos="9026"/>`},
		},
		{
			name: "packed items are separated by a space",
			html: `<h2 style="display:flex;gap:10px"><span>1</span>Executive Summary</h2>`,
			want: []string{"1 Executive Summary"},
			xml:  []string{`<w:pStyle w:val="Heading2"/>`},
		},
		{
			name: "centred flex row centres the line",
			html: `<div style="display:flex;justify-content:center;gap:8px"><span>a</span><span>b</span></div>`,
			want: []string{"a b"},
			xml:  []string{`<w:jc w:val="center"/>`},
		},
		{
			name: "hidden and empty items leave no tab behind",
			html: `<div style="display:flex;justify-content:space-between"><span>L</span><span style="display:none">H</span><span></span><span>R</span><span></span></div>`,
			want: []string{"L \tR"},
		},
		{
			name: "items with block content become blocks",
			html: `<div style="display:flex"><span>Alpha</span><div>Beta</div>Gamma</div>`,
			want: []string{"Alpha", "Beta", "Gamma"},
		},
		{
			name: "a column of inline items is one line each",
			html: `<div style="display:flex;flex-direction:column"><span>One</span><span>Two</span></div>`,
			want: []string{"One", "Two"},
		},
		{
			name: "label and value grid keeps its rows and columns",
			html: `<div style="display:grid;grid-template-columns:105px 1fr;gap:4px 10px"><strong>Core</strong><span>Go</span><strong>Focus</strong><span>APIs</span></div>`,
			want: []string{"Core\tGo", "Focus\tAPIs"},
			xml:  []string{`<w:tabs><w:tab w:val="left" w:pos="1725"/></w:tabs>`},
		},
		{
			name: "equal grid columns",
			html: `<div style="display:grid;grid-template-columns:repeat(3, 1fr)"><i>a</i><i>b</i><i>c</i><i>d</i></div>`,
			want: []string{"a\tb\tc", "d"},
			xml:  []string{`<w:tab w:val="left" w:pos="3009"/><w:tab w:val="left" w:pos="6017"/>`},
		},
		{
			name: "a grid with no columns is one item per line",
			html: `<div style="display:grid"><span>A</span><span>B</span></div>`,
			want: []string{"A", "B"},
		},
		{
			name: "inline blocks are separate boxes",
			html: `<p><span style="display:inline-block">Win</span><span style="display:inline-flex">Watch</span><span style="display:inline-block">Risk</span>!</p>`,
			want: []string{"Win Watch Risk!"},
		},
	}
	for _, tt := range tests {
		got := paragraphs(t, tt.html)
		if strings.Join(got, "|") != strings.Join(tt.want, "|") {
			t.Errorf("%s: paragraphs = %q, want %q", tt.name, got, tt.want)
		}
		if len(tt.xml) == 0 {
			continue
		}
		doc := body(t, tt.html, nil)
		pos := 0
		for _, w := range tt.xml {
			i := strings.Index(doc[pos:], w)
			if i < 0 {
				t.Errorf("%s: missing %s (in order) in\n%s", tt.name, w, doc)
				break
			}
			pos += i + len(w)
		}
	}
}

func TestBodyStylesBecomeDefaults(t *testing.T) {
	parts := convert(t, `<body style="font-family: Georgia; color: #123456; font-size: 22pt"><p>x</p><h1>y</h1></body>`, nil)
	doc, styles := string(parts["word/document.xml"]), string(parts["word/styles.xml"])
	if strings.Contains(doc, "Georgia") || strings.Contains(doc, "123456") || strings.Contains(doc, "<w:sz") {
		t.Errorf("body formatting should not be repeated on runs: %s", doc)
	}
	for _, want := range []string{`w:ascii="Georgia"`, `<w:color w:val="123456"/>`, `<w:sz w:val="44"/>`, `<w:sz w:val="80"/>`} {
		if !strings.Contains(styles, want) {
			t.Errorf("styles.xml is missing %s", want)
		}
	}
}

// A browser multiplies the font size by line-height, and Word multiplies the
// font's own line height (1.2207 times the size for Calibri), so the value is
// divided by it.
// Between two paragraphs Word leaves the larger of the space after the first
// and the space before the second, as CSS does (docs/margins.md). The Normal
// style leaves 8pt (160) after, and Heading 2 leaves 14pt (280) before.
func TestMargins(t *testing.T) {
	tests := []struct {
		name, html    string
		want, wantNot []string
	}{
		{
			name:    "without CSS the styles' spacing stays",
			html:    `<p>a</p><h2>b</h2><p>c</p>`,
			wantNot: []string{`<w:spacing`},
		},
		{
			name: "margin-top after a paragraph without CSS",
			html: `<p>a</p><p style="margin-top: 24pt">b</p>`,
			want: []string{`<w:p><w:r><w:t>a<`, `<w:spacing w:before="480"/></w:pPr><w:r><w:t>b<`},
		},
		{
			name: "each margin is written as it is, the larger one first",
			html: `<p style="margin-bottom: 24pt">a</p><p style="margin-top: 12pt">b</p>`,
			want: []string{`<w:spacing w:after="480"/></w:pPr><w:r><w:t>a<`, `<w:spacing w:before="240"/></w:pPr><w:r><w:t>b<`},
		},
		{
			name: "each margin is written as it is, the larger one second",
			html: `<p style="margin-bottom: 20pt">a</p><p style="margin-top: 30pt">b</p>`,
			want: []string{`<w:spacing w:after="400"/></w:pPr><w:r><w:t>a<`, `<w:spacing w:before="600"/></w:pPr><w:r><w:t>b<`},
		},
		{
			// A spacer between two shaded blocks keeps their spaces apart, and
			// then they add up to the larger margin.
			name: "shaded blocks with a spacer between them",
			html: `<p style="background: #eee; margin-bottom: 20pt">a</p><p style="background: #ddd; margin-top: 30pt">b</p>`,
			want: []string{`w:after="400"/></w:pPr><w:r><w:t>a<`, `w:lineRule="exact"`, `<w:spacing w:before="200"/></w:pPr><w:r><w:t>b<`},
		},
		{
			name: "an explicit zero",
			html: `<p style="margin-bottom: 0">a</p><p>b</p>`,
			want: []string{`<w:spacing w:after="0"/></w:pPr><w:r><w:t>a<`, `<w:p><w:r><w:t>b<`},
		},
		{
			name: "a reset is followed",
			html: `<style>* { margin: 0 }</style><p>a</p><p>b</p>`,
			want: []string{`<w:spacing w:after="0"/></w:pPr><w:r><w:t>a<`, `<w:spacing w:after="0"/></w:pPr><w:r><w:t>b<`},
		},
		{
			name:    "a margin before a heading leaves the heading its style",
			html:    `<p style="margin-bottom: 12pt">a</p><h2>b</h2>`,
			want:    []string{`<w:spacing w:after="240"/></w:pPr><w:r><w:t>a<`, `<w:pStyle w:val="Heading2"/></w:pPr><w:r><w:t>b<`},
			wantNot: []string{`w:before`},
		},
		{
			name: "a heading at the top without its space before",
			html: `<h2 style="margin-top: 0">t</h2>`,
			want: []string{`<w:pStyle w:val="Heading2"/><w:spacing w:before="0"/>`},
		},
		{
			name:    "a container's zero does not remove its paragraph's spacing",
			html:    `<div style="margin-bottom: 0"><p>a</p></div><p>b</p>`,
			wantNot: []string{`<w:spacing`},
		},
		{
			name: "a container's margin collapses with its first child's",
			html: `<div style="margin-top: 30pt"><p style="margin-top: 10pt">a</p></div>`,
			want: []string{`<w:spacing w:before="600"/></w:pPr><w:r><w:t>a<`},
		},
		{
			name: "a container's margin goes below its last child",
			html: `<div style="margin-bottom: 30pt"><p>a</p><p>b</p></div><p>c</p>`,
			want: []string{`<w:p><w:r><w:t>a<`, `<w:spacing w:after="600"/></w:pPr><w:r><w:t>b<`, `<w:p><w:r><w:t>c<`},
		},
		{
			name:    "a negative margin",
			html:    `<p style="margin-bottom: 30pt">a</p><p style="margin-top: -10pt">b</p>`,
			want:    []string{`<w:spacing w:after="400"/></w:pPr><w:r><w:t>a<`},
			wantNot: []string{`w:before`},
		},
		{
			name: "a negative margin before a larger one",
			html: `<p style="margin-bottom: -10pt">a</p><p style="margin-top: 30pt">b</p>`,
			want: []string{`<w:spacing w:after="0"/></w:pPr><w:r><w:t>a<`, `<w:spacing w:before="400"/></w:pPr><w:r><w:t>b<`},
		},
		{
			name: "the margins of an empty element",
			html: `<p>a</p><div style="margin: 40pt 0"></div><p>b</p>`,
			want: []string{`<w:spacing w:after="800"/></w:pPr><w:r><w:t>a<`, `<w:spacing w:before="800"/></w:pPr><w:r><w:t>b<`},
		},
		{
			// List paragraphs have contextual spacing, which would hide it.
			name: "a list item with a margin",
			html: `<ul><li>a</li><li style="margin-top: 6pt">b</li><li>c</li></ul>`,
			want: []string{
				`<w:numPr><w:ilvl w:val="0"/><w:numId w:val="1"/></w:numPr></w:pPr><w:r><w:t>a<`,
				`<w:spacing w:before="120" w:after="0"/><w:contextualSpacing w:val="0"/></w:pPr><w:r><w:t>b<`,
				`<w:numPr><w:ilvl w:val="0"/><w:numId w:val="1"/></w:numPr></w:pPr><w:r><w:t>c<`,
			},
		},
		{
			name: "a list's margin goes on its first item",
			html: `<p>a</p><ul style="margin-top: 20pt"><li>x</li></ul>`,
			want: []string{`<w:spacing w:before="400" w:after="160"/><w:contextualSpacing w:val="0"/></w:pPr><w:r><w:t>x<`},
		},
		{
			// Word has no spacing on a table, and the margin replaces the
			// 8pt that a paragraph after a table gets.
			name: "a table's margins go on the paragraphs around it",
			html: `<p>a</p><table style="margin: 20pt 0 30pt"><tr><td>x</td></tr></table><p>b</p>`,
			want: []string{`<w:spacing w:after="400"/></w:pPr><w:r><w:t>a<`, `</w:tbl><w:p><w:pPr><w:spacing w:before="600"/></w:pPr><w:r><w:t>b<`},
		},
		{
			name: "margins inside a table cell stay inside it",
			html: `<table><tr><td><p style="margin: 0">x</p><p>y</p></td></tr></table><p>z</p>`,
			want: []string{`<w:spacing w:after="0"/></w:pPr><w:r><w:t>x<`, `<w:p><w:r><w:t>y<`,
				`</w:tbl><w:p><w:pPr><w:spacing w:before="160"/></w:pPr><w:r><w:t>z<`},
		},
		{
			name: "margin-right is the right indent",
			html: `<p style="margin-right: 36pt">a</p>`,
			want: []string{`<w:ind w:right="720"/>`},
		},
		{
			// Word's left and right indents are the start and end of a
			// right-to-left paragraph, and CSS left and right are physical.
			name: "left and right margins of a right-to-left paragraph",
			html: `<p dir="rtl" style="margin-right: 36pt; margin-left: 18pt">a</p>`,
			want: []string{`<w:bidi/><w:ind w:left="720" w:right="360"/>`},
		},
		{
			name: "margin-inline-start and margin-inline",
			html: `<p dir="rtl" style="margin-inline-start: 36pt">a</p><p style="margin-inline: 10pt 20pt">b</p>`,
			want: []string{`<w:bidi/><w:ind w:left="720"/>`, `<w:ind w:left="200" w:right="400"/>`},
		},
		{
			name: "margins inside a box stay inside it",
			html: `<p>a</p><div style="margin-top: 20pt; border: 1px solid #000; padding: 4pt"><p style="margin-top: 50pt">box</p></div>`,
			want: []string{`<w:spacing w:before="400"/>`},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := body(t, tt.html, nil)
			pos := 0
			for _, w := range tt.want {
				i := strings.Index(got[pos:], w)
				if i < 0 {
					t.Fatalf("missing (or out of order) %q in:\n%s", w, got)
				}
				pos += i + len(w)
			}
			for _, w := range tt.wantNot {
				if strings.Contains(got, w) {
					t.Errorf("unexpected %q in:\n%s", w, got)
				}
			}
		})
	}
}

func TestLineHeight(t *testing.T) {
	tests := []struct {
		name, html, want string
	}{
		{"number", `<p style="line-height: 1.5">x</p>`, `w:line="295"`},
		{"percentage", `<p style="line-height: 150%">x</p>`, `w:line="295"`},
		{"length", `<p style="line-height: 16.5pt">x</p>`, `w:line="295"`},
		{"normal is single spacing", `<div style="line-height: 2"><p style="line-height: normal">x</p></div>`, `w:line="240"`},
		{"another font", `<p style="font-family: Georgia; line-height: 1.5">x</p>`, `w:line="317"`},
		{"a font not in the table", `<p style="font-family: Foo; line-height: 1.5">x</p>`, `w:line="308"`},
		{"the font of the paragraph, not of the rule", `<div style="line-height: 1.5"><p style="font-family: Georgia">x</p></div>`, `w:line="317"`},
		{"code block", `<pre style="line-height: 1.5">x</pre>`, `w:line="318"`},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := body(t, tt.html, nil); !strings.Contains(got, tt.want) {
				t.Errorf("missing %s in %s", tt.want, got)
			}
		})
	}

	parts := convert(t, `<body style="font-family: Verdana; line-height: 1.5"><p>x</p></body>`, nil)
	if !strings.Contains(string(parts["word/styles.xml"]), `<w:spacing w:after="160" w:line="296" w:lineRule="auto"/>`) {
		t.Errorf("line height on body: want 1.5 / 1.2153 in the document defaults")
	}
	if strings.Contains(string(parts["word/document.xml"]), `w:line=`) {
		t.Errorf("line height on body should not be repeated on paragraphs")
	}
	parts = convert(t, `<p>x</p>`, nil)
	if !strings.Contains(string(parts["word/styles.xml"]), `w:line="264"`) || strings.Contains(string(parts["word/document.xml"]), `w:line=`) {
		t.Errorf("a document without line-height should keep the default spacing")
	}
}

func TestMetadata(t *testing.T) {
	parts := convert(t, `<html lang="fr"><head><title> A  &amp; B </title><meta name="author" content="Zoë">
		<meta name="description" content="d"><meta name="keywords" content="k1, k2"></head><body>x</body></html>`, nil)
	core := string(parts["docProps/core.xml"])
	for _, want := range []string{
		"<dc:title>A &amp; B</dc:title>", "<dc:creator>Zoë</dc:creator>", "<dc:description>d</dc:description>",
		"<cp:keywords>k1, k2</cp:keywords>", "<dc:language>fr</dc:language>", "2026-01-02T03:04:05Z",
	} {
		if !strings.Contains(core, want) {
			t.Errorf("core.xml is missing %q:\n%s", want, core)
		}
	}
	if !strings.Contains(string(parts["word/styles.xml"]), `<w:lang w:val="fr"/>`) {
		t.Error("document language was not applied to the styles")
	}
}

func TestPageSetup(t *testing.T) {
	doc := string(convert(t, "x", &Options{Page: Page{Size: Letter, Landscape: true, Margins: Margins{720, 720, 720, 720}}})["word/document.xml"])
	want := `<w:pgSz w:w="15840" w:h="12240" w:orient="landscape"/><w:pgMar w:top="720" w:right="720" w:bottom="720" w:left="720"`
	if !strings.Contains(doc, want) {
		t.Errorf("got %s", doc[strings.Index(doc, "<w:sectPr>"):])
	}
	doc = string(convert(t, "x", nil)["word/document.xml"])
	if !strings.Contains(doc, `<w:pgSz w:w="11906" w:h="16838"/><w:pgMar w:top="1440"`) {
		t.Errorf("default page should be A4 with one inch margins: %s", doc[strings.Index(doc, "<w:sectPr>"):])
	}
}

func TestInvalidCharactersAreDropped(t *testing.T) {
	parts := convert(t, "<p title='\x01'>a\x01b\x0bc\uFFFEd \xff e</p>", nil)
	checkPackage(t, parts)
	got := paragraphs(t, "<p>a\x01b\x0bc\uFFFEd</p>")
	if len(got) != 1 || got[0] != "abcd" {
		t.Errorf("got %q", got)
	}
}

func TestEncodingDetection(t *testing.T) {
	// "café" in Latin-1, declared by a meta element.
	src := "<meta charset=\"iso-8859-1\"><p>caf\xe9</p>"
	got := paragraphs(t, src)
	if len(got) != 1 || got[0] != "café" {
		t.Errorf("got %q", got)
	}
}

func TestWarnings(t *testing.T) {
	var got []string
	opts := &Options{Warn: func(w Warning) { got = append(got, w.Code) }}
	convert(t, `<img src="a.png"><img src="a.png"><svg></svg><math><mi>x</mi></math><ol reversed><li>a</li></ol>`, opts)
	want := "image,math,list"
	if strings.Join(got, ",") != want {
		t.Errorf("got %v, want %s", got, want)
	}
}

// mediaParts returns the media parts of a package by extension.
func mediaParts(parts map[string][]byte) map[string][][]byte {
	out := map[string][][]byte{}
	for name, data := range parts {
		if strings.HasPrefix(name, "word/media/") {
			ext := name[strings.LastIndexByte(name, '.')+1:]
			out[ext] = append(out[ext], data)
		}
	}
	return out
}

// Inline SVG and SVG files become pictures: a PNG rendering that every
// reader shows, and the drawing itself for readers that support SVG.
func TestSVG(t *testing.T) {
	t.Run("inline drawing", func(t *testing.T) {
		html := `<p style="color:#ff0000">Logo <svg width="24" height="12" viewBox="0 0 2 1" onload="alert(1)"><title>Brand mark</title>` +
			`<script>alert(1)</script><rect width="2" height="1" fill="currentColor"/></svg></p>`
		parts := convert(t, html, nil)
		checkPackage(t, parts)
		doc := string(parts["word/document.xml"])
		for _, want := range []string{
			`<wp:extent cx="228600" cy="114300"/>`, `descr="Brand mark"`,
			`"><a:extLst><a:ext uri="{96DAC541-7B7A-43D3-8B79-37D633B846F1}">`,
			`<asvg:svgBlip xmlns:asvg="http://schemas.microsoft.com/office/drawing/2016/SVG/main" r:embed="rId`,
		} {
			if !strings.Contains(doc, want) {
				t.Errorf("missing %s in\n%s", want, doc)
			}
		}
		media := mediaParts(parts)
		if len(media["png"]) != 1 || len(media["svg"]) != 1 {
			t.Fatalf("media = %v parts, want one png and one svg", len(media))
		}
		drawing := string(media["svg"][0])
		if !strings.Contains(drawing, `color="#FF0000"`) || strings.Contains(drawing, "alert") {
			t.Errorf("embedded svg: %s", drawing)
		}
		img, err := png.Decode(bytes.NewReader(media["png"][0]))
		if err != nil {
			t.Fatal(err)
		}
		if b := img.Bounds(); b.Dx() != 48 || b.Dy() != 24 {
			t.Errorf("fallback is %v, want 48x24 (twice the CSS size)", b)
		}
		if r, g, _, a := img.At(24, 12).RGBA(); r>>8 != 255 || g != 0 || a>>8 != 255 {
			t.Errorf("fallback pixel is not the text colour: %d %d %d", r>>8, g>>8, a>>8)
		}
		if !strings.Contains(string(parts["[Content_Types].xml"]), `<Default Extension="svg" ContentType="image/svg+xml"/>`) {
			t.Error("svg content type not declared")
		}
	})
	t.Run("sized by CSS, decorative", func(t *testing.T) {
		html := `<style>.spark{width:68px;height:24px}</style><svg class="spark" viewBox="0 0 34 12" fill="none" aria-hidden="true"><title>x</title>` +
			`<polyline points="1,10 33,2" stroke="#2563eb"/></svg>`
		doc := body(t, html, nil)
		if !strings.Contains(doc, `<wp:extent cx="647700" cy="228600"/>`) || !strings.Contains(doc, `descr=""`) {
			t.Errorf("got %s", doc)
		}
	})
	t.Run("svg file in img", func(t *testing.T) {
		src := "data:image/svg+xml," + url.PathEscape(`<svg xmlns="http://www.w3.org/2000/svg" width="10" height="20"><circle cx="5" cy="5" r="4"/></svg>`)
		parts := convert(t, `<img src="`+src+`" alt="dot">`, nil)
		doc := string(parts["word/document.xml"])
		if !strings.Contains(doc, `<wp:extent cx="95250" cy="190500"/>`) || !strings.Contains(doc, "svgBlip") || !strings.Contains(doc, `descr="dot"`) {
			t.Errorf("got %s", doc)
		}
	})
	t.Run("identical drawings are stored once", func(t *testing.T) {
		icon := `<svg width="8" height="8"><rect width="8" height="8"/></svg>`
		media := mediaParts(convert(t, "<p>"+icon+icon+icon+"</p>", nil))
		if len(media["png"]) != 1 || len(media["svg"]) != 1 {
			t.Errorf("media: %d png, %d svg; want 1 each", len(media["png"]), len(media["svg"]))
		}
	})
	t.Run("sprite sheets and hidden drawings are skipped", func(t *testing.T) {
		html := `<svg width="0" height="0"><symbol id="i"><path d="M0 0h1"/></symbol></svg><svg style="display:none"><rect width="1" height="1"/></svg><p>x</p>`
		if doc := body(t, html, nil); strings.Contains(doc, "<w:drawing>") {
			t.Errorf("got %s", doc)
		}
	})
}

func TestResourceLoader(t *testing.T) {
	var asked []string
	opts := &Options{
		BaseURL: "https://example.com/docs/page.html",
		Resources: func(ctx context.Context, url string) ([]byte, error) {
			asked = append(asked, url)
			if strings.HasSuffix(url, ".css") {
				return []byte("p { color: #abcdef }"), nil
			}
			return os.ReadFile("testdata/dot.png")
		},
	}
	got := body(t, `<link rel="stylesheet" href="../s.css"><p><img src="img/dot.png"> <a href="next.html">n</a></p>`, opts)
	if strings.Join(asked, " ") != "https://example.com/s.css https://example.com/docs/img/dot.png" {
		t.Errorf("loader was asked for %v", asked)
	}
	if !strings.Contains(got, "ABCDEF") || !strings.Contains(got, "<w:drawing>") {
		t.Errorf("stylesheet or image was not used: %s", got)
	}
	rels := string(convert(t, `<a href="next.html">n</a>`, opts)["word/_rels/document.xml.rels"])
	if !strings.Contains(rels, `Target="https://example.com/docs/next.html" TargetMode="External"`) {
		t.Errorf("relative link was not resolved: %s", rels)
	}
}

func TestDirLoader(t *testing.T) {
	dir := t.TempDir()
	inner := filepath.Join(dir, "site")
	if err := os.MkdirAll(filepath.Join(inner, "img"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(inner, "img", "a.txt"), []byte("ok"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "secret.txt"), []byte("secret"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(dir, "secret.txt"), filepath.Join(inner, "link.txt")); err != nil {
		t.Skip("symlinks are not available")
	}
	load := DirLoader(inner)
	ctx := context.Background()
	if b, err := load(ctx, "img/a.txt?v=1#frag"); err != nil || string(b) != "ok" {
		t.Errorf("file inside the directory: %q, %v", b, err)
	}
	for _, ref := range []string{
		"../secret.txt", "img/../../secret.txt", filepath.Join(dir, "secret.txt"), "link.txt",
		"file:///etc/passwd", "https://example.com/x.png", "//example.com/x.png", "", "missing.png",
	} {
		if b, err := load(ctx, ref); err == nil {
			t.Errorf("loading %q should fail, got %q", ref, b)
		}
	}
}

func TestContextCancelled(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := ConvertString(ctx, "<p>x</p>", nil); err == nil {
		t.Error("expected an error from a cancelled context")
	}
}

func TestDeepNesting(t *testing.T) {
	html := strings.Repeat("<div>", 150) + "deep" + strings.Repeat("</div>", 150) +
		strings.Repeat("<ul><li>", 100) + "list" +
		strings.Repeat("<table><tr><td>", 50) + "cell"
	checkPackage(t, convert(t, html, nil))

	// The HTML parser limits nesting to 512 open elements. Beyond that the
	// conversion fails cleanly instead of exhausting the stack.
	tooDeep := strings.Repeat("<div>", 5000) + "x"
	if _, err := ConvertString(context.Background(), tooDeep, nil); err == nil {
		t.Error("expected an error for input nested thousands of levels deep")
	}
}

func TestLargeTable(t *testing.T) {
	var b strings.Builder
	b.WriteString("<style>tr:nth-child(even) td { background: #eee }</style><table>")
	for i := 0; i < 2000; i++ {
		b.WriteString("<tr><td>a</td><td>b</td><td>c</td></tr>")
	}
	b.WriteString("</table><table><tr>")
	for i := 0; i < 200; i++ {
		b.WriteString(`<td colspan="3" rowspan="2">wide</td>`)
	}
	b.WriteString("</tr></table>")
	parts := convert(t, b.String(), nil)
	checkPackage(t, parts)
	if n := strings.Count(string(parts["word/document.xml"]), `w:fill="EEEEEE"`); n != 3000 {
		t.Errorf("striped %d cells, want 3000", n)
	}
}

// Small fixed-size boxes with a background are icon badges. They stay
// inline, shaded as characters, instead of becoming a shaded paragraph
// across the whole width.
func TestBadges(t *testing.T) {
	const nb = "\u00a0"
	tests := []struct {
		name    string
		html    string
		want    []string // paragraph texts
		xml     []string // in order
		wantNot []string
	}{
		{
			name: "badge beside a label in a spread row",
			html: `<div style="display:flex;justify-content:space-between"><span>Website Visits</span>` +
				`<span style="display:flex;width:28px;height:28px;background:#eff6ff;color:#2563eb">&#8599;</span></div>`,
			want:    []string{"Website Visits \t" + nb + "↗" + nb},
			xml:     []string{`<w:tab w:val="right"`, `Website Visits`, `<w:shd w:val="clear" w:color="auto" w:fill="EFF6FF"/>`, `↗`},
			wantNot: []string{`<w:pPr><w:shd`},
		},
		{
			name: "badge before a block of text starts its first line",
			html: `<div style="display:flex;gap:11px"><div style="display:flex;width:24px;height:24px;background:#dcfce7">&#10003;</div>` +
				`<div><strong style="display:block">Organic search grew</strong><p>Up 18% on September.</p></div></div>`,
			want:    []string{nb + "✓" + nb + " Organic search grew", "Up 18% on September."},
			xml:     []string{`w:fill="DCFCE7"`, `✓`, `Organic search grew`},
			wantNot: []string{`<w:pPr><w:shd`},
		},
		{
			name: "a number before a block of text",
			html: `<div style="display:flex"><span>1</span><div><p>First step</p><p>Details</p></div></div>`,
			want: []string{"1 First step", "Details"},
		},
		{
			name: "a wide box keeps paragraph shading",
			html: `<div style="width:300px;background:#eeeeee">Wide box</div>`,
			want: []string{"Wide box"},
			xml:  []string{`<w:pPr><w:shd w:val="clear" w:color="auto" w:fill="EEEEEE"/>`},
		},
		{
			name: "a small box with a sentence is not a badge",
			html: `<div style="width:40px;background:#eeeeee">A longer note</div>`,
			want: []string{"A longer note"},
			xml:  []string{`<w:pPr><w:shd`},
		},
		{
			name: "a badge before a table keeps its own line",
			html: `<div style="display:flex"><span style="display:block;width:20px;background:#fef3c7">!</span><table><tr><td>cell</td></tr></table></div>`,
			want: []string{nb + "!" + nb, "cell"},
		},
	}
	for _, tt := range tests {
		got := paragraphs(t, tt.html)
		if strings.Join(got, "|") != strings.Join(tt.want, "|") {
			t.Errorf("%s: paragraphs = %q, want %q", tt.name, got, tt.want)
		}
		doc := body(t, tt.html, nil)
		pos := 0
		for _, w := range tt.xml {
			i := strings.Index(doc[pos:], w)
			if i < 0 {
				t.Errorf("%s: missing %s (in order) in\n%s", tt.name, w, doc)
				break
			}
			pos += i + len(w)
		}
		for _, w := range tt.wantNot {
			if strings.Contains(doc, w) {
				t.Errorf("%s: unexpected %s in\n%s", tt.name, w, doc)
			}
		}
	}
}

// gridCols returns the column widths of each table in document order.
func gridCols(doc string) [][]int {
	var out [][]int
	re := regexp.MustCompile(`<w:gridCol w:w="(\d+)"/>`)
	for _, grid := range regexp.MustCompile(`<w:tblGrid>(.*?)</w:tblGrid>`).FindAllStringSubmatch(doc, -1) {
		var cols []int
		for _, m := range re.FindAllStringSubmatch(grid[1], -1) {
			w, _ := strconv.Atoi(m[1])
			cols = append(cols, w)
		}
		out = append(out, cols)
	}
	return out
}

func sum(v []int) int {
	t := 0
	for _, x := range v {
		t += x
	}
	return t
}

// Columns are sized from their content, as a browser's automatic table
// layout does: no column is narrower than its longest word, and the room
// left over goes to the columns with the most text.
func TestTableColumnWidths(t *testing.T) {
	const textWidth = 9026 // A4 with one inch margins

	// A wide table like a channel breakdown: long names, short numbers.
	var b strings.Builder
	b.WriteString(`<table style="width:100%;font-size:12.5px"><thead><tr><th style="text-transform:uppercase">Channel</th>`)
	for _, h := range []string{"Spend", "Visits", "Leads", "Share", "Conv. Rate", "CPL", "Leads MoM", "Signal"} {
		b.WriteString("<th>" + h + "</th>")
	}
	b.WriteString("</tr></thead><tbody>")
	for _, name := range []string{"Paid Search (Google &amp; Bing)", "Organic Search (SEO &amp; Content)", "Referral &amp; Partner Co-Marketing", "Blended Portfolio"} {
		b.WriteString("<tr><td>" + name + "</td><td>$68,400</td><td>46,200</td><td>2,125</td><td>37.7%</td><td>4.60%</td><td>$32.19</td><td>+26.4%</td><td>Scale</td></tr>")
	}
	b.WriteString("</tbody></table>")
	cols := gridCols(body(t, b.String(), nil))[0]
	if len(cols) != 9 || sum(cols) > textWidth || sum(cols) < textWidth-9 {
		t.Fatalf("wide table: columns %v (sum %d), want 9 filling %d", cols, sum(cols), textWidth)
	}
	for i := 1; i < 9; i++ {
		if cols[0] <= cols[i] {
			t.Errorf("wide table: the name column (%d) should be wider than column %d (%d): %v", cols[0], i, cols[i], cols)
		}
	}
	// "$68,400" at 9.4pt is about 40pt of text plus the cell margins.
	if cols[1] < 1000 {
		t.Errorf("wide table: the spend column is %d twips, too narrow for $68,400: %v", cols[1], cols)
	}
	// "Co-Marketing" must fit on a line in the name column.
	if cols[0] < 1400 {
		t.Errorf("wide table: the name column is %d twips, narrower than its longest word: %v", cols[0], cols)
	}

	// A crowded table, like the dashboard's in its panel on A4: narrower
	// cell margins make room so that words stay whole.
	b.Reset()
	b.WriteString(`<div style="border:1px solid #e2e8f0;padding:16px 18px"><table style="width:100%;font-size:12.5px"><thead><tr>`)
	for _, h := range []string{"Channel", "Spend", "Visits", "Leads", "Lead Share", "Conv. Rate", "CPL", "Leads MoM", "Action Signal"} {
		b.WriteString(`<th style="text-transform:uppercase;font-size:11px">` + h + "</th>")
	}
	b.WriteString(`</tr></thead><tbody><tr><td>Referral &amp; Partner Co-Marketing</td><td>$14,480</td><td>16,520</td><td>353</td><td>6.3%</td><td>2.14%</td><td>$41.02</td><td>+12.1%</td><td>CRO Landing Page</td></tr></tbody>`)
	b.WriteString(`<tfoot><tr style="font-weight:700"><td>Total / Blended Portfolio</td><td>$160,180</td><td>148,420</td><td>5,640</td><td>100%</td><td>3.80%</td><td>$28.40</td><td>+21.8%</td><td>Exceeding Plan</td></tr></tfoot></table></div>`)
	doc := body(t, b.String(), nil)
	if !strings.Contains(doc, `<w:tblCellMar><w:left w:w="57" w:type="dxa"/><w:right w:w="57" w:type="dxa"/></w:tblCellMar>`) {
		t.Errorf("crowded table: no narrow cell margins in\n%s", doc)
	}
	cols = gridCols(doc)[1]
	// Bold "$160,180" is about 50pt of text.
	if cols[1] < 1100 {
		t.Errorf("crowded table: the spend column is %d twips, too narrow for $160,180: %v", cols[1], cols)
	}
	if !regexp.MustCompile(`<w:tcMar>`).MatchString(doc) || strings.Count(doc, "<w:tblCellMar>") != 1 {
		t.Errorf("crowded table: only the inner table should get narrow margins")
	}

	// Text is measured in the style of the element holding it: semibold
	// names and letter-spaced capitals are wider than the cell's own text.
	b.Reset()
	b.WriteString(`<table style="font-size:12.5px"><tr><th style="text-transform:uppercase;letter-spacing:0.2em;font-size:11px">Share</th><th>x</th></tr>`)
	b.WriteString(`<tr><td><div style="font-weight:600;font-size:20px">Marketing</div></td><td>y</td></tr></table>`)
	plain := gridCols(body(t, `<table style="font-size:12.5px"><tr><th>Share</th><th>x</th></tr><tr><td><div>Marketing</div></td><td>y</td></tr></table>`, nil))[0]
	styled := gridCols(body(t, b.String(), nil))[0]
	// 20px semibold "Marketing" is about 1.6 times as wide as 12.5px.
	if styled[0] < plain[0]+(plain[0]-216)/2 {
		t.Errorf("styled text: column %d, plain %d; inner styles were not measured", styled[0], plain[0])
	}

	// Without a width, the table shrinks to its content.
	cols = gridCols(body(t, `<table><tr><td>a</td><td>bb</td></tr></table>`, nil))[0]
	if sum(cols) > textWidth/3 {
		t.Errorf("short table: columns %v should shrink to their content", cols)
	}

	// Declared widths are kept; the other columns share the rest.
	cols = gridCols(body(t, `<table style="width:100%"><col style="width:50%"><tr><td>a</td><td>short</td><td>a much longer cell of text that wants room</td></tr></table>`, nil))[0]
	if cols[0] != textWidth/2 {
		t.Errorf("declared width: column 0 is %d, want %d: %v", cols[0], textWidth/2, cols)
	}
	if cols[2] <= cols[1] {
		t.Errorf("declared width: the longer text should get more room: %v", cols)
	}

	// When the longest words cannot all fit, the widest column gives way
	// first and the narrow ones keep their words whole.
	long := strings.Repeat("Supercalifragilistic", 8)
	cols = gridCols(body(t, `<table><tr><td>`+long+`</td><td>Revenue</td><td>Margin</td></tr></table>`, nil))[0]
	if sum(cols) > textWidth {
		t.Errorf("overfull table: columns %v exceed the text width", cols)
	}
	if cols[1] < 900 || cols[2] < 850 {
		t.Errorf("overfull table: the short columns were squeezed: %v", cols)
	}
}

func TestTablePictureWidths(t *testing.T) {
	const img = `<img src="` + pngDataURI + `" `
	cols := func(cell string) []int {
		table := `<table style="width:100%"><tr><td>` + cell + `</td><td>Annual report</td></tr></table>`
		return gridCols(body(t, table, nil))[0]
	}

	// 32 CSS pixels and 24 points are the same size. Neither should
	// take most of the table away from the longer text.
	want := cols(img + `width="32">`)
	if want[0] >= want[1] {
		t.Fatalf("small picture gets the wider column: %v", want)
	}
	unknown := cols(img + `>`)
	tests := []struct {
		name, cell string
		widths     []int
	}{
		{"points", img + `style="width:24pt">`, want},
		{"stylesheet", `<style>.logo { width:2em; font-size:12pt }</style>` + img + `class="logo" width="320">`, want},
		{"svg", `<svg width="32" height="32"><rect width="32" height="32"/></svg>`, want},
		{"svg style", `<svg width="320" height="320" style="width:24pt"><rect width="32" height="32"/></svg>`, want},
		// A percentage depends on the column itself, so it has no fixed
		// width to measure, even when it overrides a width attribute.
		{"percentage", img + `width="32" style="width:25%">`, unknown},
		{"auto", img + `width="32" style="width:auto">`, unknown},
		{"hidden", img + `style="display:none">Logo`, cols("Logo")},
	}
	for _, tt := range tests {
		if got := cols(tt.cell); !slices.Equal(got, tt.widths) {
			t.Errorf("%s: columns %v, want %v", tt.name, got, tt.widths)
		}
	}
}

// TestPandocReadsOutput uses the pandoc program, if installed, as an
// independent reader: it must open our files and find the same structure.
// pandoc is only ever run as a separate program on our own output.
func TestPandocReadsOutput(t *testing.T) {
	pandoc, err := exec.LookPath("pandoc")
	if err != nil {
		t.Skip("pandoc is not installed")
	}
	src, err := os.ReadFile("testdata/kitchen-sink.html")
	if err != nil {
		t.Fatal(err)
	}
	data, err := ConvertString(context.Background(), string(src), nil)
	if err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(t.TempDir(), "out.docx")
	if err := os.WriteFile(file, data, 0o644); err != nil {
		t.Fatal(err)
	}
	out, err := exec.Command(pandoc, file, "-t", "markdown", "--wrap=none").CombinedOutput()
	if err != nil {
		t.Fatalf("pandoc could not read the output: %v\n%s", err, out)
	}
	md := string(out)
	for _, want := range []string{
		"# Quarterly Report",
		"## Lists & things",
		"**bold**", "*emphatic*", "H~2~O", "E=mc^2^", "`inline code`",
		`[link](https://example.com/a%20b?q=1&r=2 "Example")`,
		"[internal link](#lists-things)",
		"- One",
		"c.  Nested c",
		"1.  First",
		"1.  Restarted",
		"- [x] Done",
		`fmt.Println("hi & bye")`,
		": Table 1. Sales",
		"| North",
		"![Figure 1. A dot](media/image1.png)",
		"New page.",
	} {
		if !strings.Contains(md, want) {
			t.Errorf("pandoc output is missing %q", want)
		}
	}
	for _, bad := range []string{"You should not see this", "Nor this"} {
		if strings.Contains(md, bad) {
			t.Errorf("pandoc output contains hidden text %q", bad)
		}
	}
}

// TestSchema validates the generated WordprocessingML against the ECMA-376
// transitional schema with xmllint. The schema files are not part of the
// repository; see docs/design.md for how to fetch them into oracle/xsd. The
// test is skipped when they or xmllint are missing.
func TestSchema(t *testing.T) {
	xmllint, err := exec.LookPath("xmllint")
	if err != nil {
		t.Skip("xmllint is not installed")
	}
	schema := filepath.Join("oracle", "xsd", "wml.xsd")
	if _, err := os.Stat(schema); err != nil {
		t.Skip("ECMA-376 schema not found in oracle/xsd")
	}
	type input struct {
		name, html string
		opts       *Options
		// Parts copied unchanged from a reference document are its author's
		// responsibility, not ours, so they are not validated.
		copied []string
	}
	var inputs []input
	for _, file := range testdataFiles(t) {
		src, err := os.ReadFile(file)
		if err != nil {
			t.Fatal(err)
		}
		inputs = append(inputs, input{name: strings.TrimSuffix(filepath.Base(file), ".html"), html: string(src),
			opts: &Options{Resources: DirLoader("testdata")}})
	}
	inputs = append(inputs,
		input{name: "notes-toc", opts: &Options{TOC: true}, html: `<style>@page { size: letter landscape; margin: 1in 2cm }
td, th { padding: 6px 12px }</style>
<h1>One</h1><p>Text<a href="#fn1" class="footnote-ref" id="fnref1" role="doc-noteref"><sup>1</sup></a> more.</p>
<h2>Two</h2><table><tr><th>A</th><td style="padding: 2px">1</td></tr></table>
<pre><code class="hljs language-go"><span class="hljs-keyword">func</span> <span class="hljs-title function_">main</span>()</code></pre>
<section class="footnotes" role="doc-endnotes"><hr><ol><li id="fn1"><p>The <em>note</em> with <a href="https://example.com/">a link</a>.` +
			`<a href="#fnref1" role="doc-backlink">↩︎</a></p></li></ol></section>`},
		input{name: "pagination", html: `<h2 style="break-after: avoid; letter-spacing: 1px; color: #336699">Title</h2>` +
			`<p style="break-inside: avoid; break-before: avoid"><b style="letter-spacing: -0.5pt; font-size: 14pt">a</b></p>` +
			`<table><thead><tr style="height: 30pt; break-inside: avoid"><th>h</th></tr></thead><tr><td height="40">d</td></tr></table>`},
		input{name: "numbers", opts: &Options{TOC: true}, html: clauseCSS + headingCSS + `<nav role="doc-toc"></nav><h1>a</h1><h2>b</h2><p class="n">c</p><h1 class="plain">d</h1>` +
			`<ol class="c" start="3"><li>e<ol><li><p>f</p><p style="margin-left: 9pt">g</p></li></ol></li></ol><ol class="c" data-continue><li data-no-number><ol><li>h</li></ol></li></ol>` +
			`<style>h3{counter-increment:k;text-indent:72pt} h3::before{position:absolute;left:36pt;content:"Article " counter(n1,upper-roman) "." counter(k);color:#ff0000;background:#eeeeee}</style><h3>i</h3><h3 style="margin-left:0">j</h3>` +
			`<style>@counter-style p{system:extends lower-alpha;prefix:"(";suffix:")"}</style><ol style="list-style:p;padding-left:20pt"><li>k</li></ol>`},
		input{name: "text", html: `<p><b><s style="text-decoration: line-through underline double #ff0000; color: #00ff00; letter-spacing: 1pt">a</s></b></p>` +
			`<p style="font-size: 24pt; text-align: center"><br></p><p>a <span id="b">b <a href="#b">c</a></span></p>`},
		input{name: "borders", html: `<table><tr><td style="border: none">a</td><td style="border-bottom: 0">b</td></tr></table>`},
		input{name: "margins", html: `<p style="margin-bottom: 24pt">a</p><h2 style="margin-top: 0">b</h2>` +
			`<ul><li>c</li><li style="margin-top: 6pt">d</li></ul><table style="margin-top: 12pt"><tr><td>e</td></tr></table><p>f</p>`},
		input{name: "rtl", html: `<table dir="rtl" align="right"><tr><td style="border-left: 3pt solid #ff0000; padding-left: 4pt">a</td><td>b</td></tr></table>` +
			`<p dir="rtl" style="margin-right: 36pt">c</p><blockquote dir="rtl" style="border-inline-start: 2pt solid #cccccc"><p>d</p></blockquote>`},
		input{name: "pages", html: pagesCSS + `<header hidden><p>Page <span data-field="page">1</span></p></header>` +
			`<header data-page="even" hidden><table><tr><td><img src="` + pngDataURI + `" alt="Logo"></td></tr></table></header><footer data-page="first" hidden></footer>` +
			`<p>a</p><section class="wide"><footer hidden><p><a href="https://example.com/">b</a></p></footer><table><tr><td>c</td></tr></table></section><p>d</p>`},
		input{name: "reference", html: refHTML, opts: &Options{Reference: refDocx(t), TOC: true},
			copied: []string{"header1.xml", "footer2.xml", "fontTable.xml"}},
	)
	dir := t.TempDir()
	var files []string
	for _, in := range inputs {
		parts := convert(t, in.html, in.opts)
		// Every WordprocessingML part: document, styles, numbering, settings,
		// footnotes, and headers and footers when there are any.
		for part, data := range parts {
			rest, ok := strings.CutPrefix(part, "word/")
			if !ok || !strings.HasSuffix(rest, ".xml") || strings.Contains(rest, "/") || slices.Contains(in.copied, rest) {
				continue
			}
			name := filepath.Join(dir, in.name+"-"+rest)
			if err := os.WriteFile(name, data, 0o644); err != nil {
				t.Fatal(err)
			}
			files = append(files, name)
		}
	}
	for _, want := range []string{"notes-toc-footnotes.xml", "reference-styles.xml", "reference-numbering.xml", "pages-header2.xml", "pages-footer3.xml"} {
		if !slices.Contains(files, filepath.Join(dir, want)) {
			t.Fatalf("%s was not produced, so it is not validated", want)
		}
	}
	// Forward slashes, so xmllint sees one path for wml.xsd when shared-math.xsd imports it.
	args := append([]string{"--noout", "--schema", filepath.ToSlash(schema)}, files...)
	if out, err := exec.Command(xmllint, args...).CombinedOutput(); err != nil {
		var bad []string
		for _, line := range strings.Split(string(out), "\n") {
			if line != "" && !strings.HasSuffix(line, " validates") {
				bad = append(bad, line)
			}
		}
		t.Fatalf("schema validation failed: %v\n%s", err, strings.Join(bad, "\n"))
	}
}

func FuzzConvert(f *testing.F) {
	for _, file := range testdataFiles(f) {
		src, err := os.ReadFile(file)
		if err != nil {
			f.Fatal(err)
		}
		f.Add(string(src))
	}
	f.Add(`<table><tr><td rowspan=0 colspan=999>x<td rowspan=3><tr><td colspan=-1>`)
	f.Add(`<style>a b c d e f g h{color:red} @media print{p{}} x:nth-child(-n+3){}</style><p style="font:bold 1e9px/0 x;margin:-1px">`)
	f.Add(`<ol start=99999999999><li value=x><ul><li><ol><li></ol></ul></ol><a href="#%zz">`)
	f.Add(`<style>@page w{size:1in 99in;margin:9in} .w{page:w}</style><header hidden><div class=w>x</div></header><section class=w><header hidden data-page=even><span data-field=page>` +
		`</header><table><tr><td class=w></table></section><p style="page:q"><span data-field=pages>9`)
	f.Fuzz(func(t *testing.T, html string) {
		data, err := ConvertString(context.Background(), html, &Options{Created: fixedTime})
		if err != nil {
			t.Fatalf("ConvertString: %v", err)
		}
		checkPackage(t, unzip(t, data))
	})
}

func BenchmarkConvert(b *testing.B) {
	src, err := os.ReadFile("testdata/kitchen-sink.html")
	if err != nil {
		b.Fatal(err)
	}
	doc := strings.Repeat(string(src), 20)
	b.SetBytes(int64(len(doc)))
	b.ReportAllocs()
	for b.Loop() {
		if err := Convert(context.Background(), strings.NewReader(doc), io.Discard, nil); err != nil {
			b.Fatal(err)
		}
	}
}
