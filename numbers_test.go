package htmltodocx

import (
	"encoding/xml"
	"fmt"
	"math/rand"
	"reflect"
	"regexp"
	"strconv"
	"strings"
	"testing"
)

// The parts of a package that say how paragraphs are numbered.
type numXML struct {
	Abstracts []struct {
		ID     int `xml:"abstractNumId,attr"`
		Levels []struct {
			Level int       `xml:"ilvl,attr"`
			Start intVal    `xml:"start"`
			Fmt   strVal    `xml:"numFmt"`
			Text  strVal    `xml:"lvlText"`
			Legal *struct{} `xml:"isLgl"`
			Ind   indXML    `xml:"pPr>ind"`
		} `xml:"lvl"`
	} `xml:"abstractNum"`
	Nums []struct {
		ID        int    `xml:"numId,attr"`
		Abstract  intVal `xml:"abstractNumId"`
		Overrides []struct {
			Level int    `xml:"ilvl,attr"`
			Start intVal `xml:"startOverride"`
		} `xml:"lvlOverride"`
	} `xml:"num"`
}

type intVal struct {
	V int `xml:"val,attr"`
}
type strVal struct {
	V string `xml:"val,attr"`
}
type indXML struct {
	Left    string `xml:"left,attr"`
	Hanging string `xml:"hanging,attr"`
	First   string `xml:"firstLine,attr"`
}
type numPrXML struct {
	Level intVal  `xml:"ilvl"`
	ID    *intVal `xml:"numId"`
}

type numbered struct {
	label, text string
	ind         indXML // the paragraph's, or else that of its level
}

// numbers counts as Word does, from the files alone, and returns the label of
// every paragraph. Counters belong to the definition. An instance starts the
// levels it overrides again when it is first used.
func numbers(t testing.TB, html string) []numbered {
	t.Helper()
	parts := convert(t, html, nil)
	checkPackage(t, parts)
	var num numXML
	if data := parts["word/numbering.xml"]; data != nil {
		if err := xml.Unmarshal(data, &num); err != nil {
			t.Fatal(err)
		}
	}
	var styles struct {
		Styles []struct {
			ID  string    `xml:"styleId,attr"`
			Num *numPrXML `xml:"pPr>numPr"`
		} `xml:"style"`
	}
	if err := xml.Unmarshal(parts["word/styles.xml"], &styles); err != nil {
		t.Fatal(err)
	}
	type counters struct {
		count, start [9]int
		used         [9]bool
	}
	state, seen := map[int]*counters{}, map[int]bool{}
	var out []numbered
	dec := xml.NewDecoder(strings.NewReader(string(parts["word/document.xml"])))
	for {
		tok, err := dec.Token()
		if err != nil {
			return out
		}
		el, ok := tok.(xml.StartElement)
		if !ok || el.Name.Local != "p" {
			continue
		}
		var p struct {
			Style strVal    `xml:"pPr>pStyle"`
			Num   *numPrXML `xml:"pPr>numPr"`
			Ind   *indXML   `xml:"pPr>ind"`
			Runs  []struct {
				Text string `xml:"t"`
			} `xml:"r"`
		}
		if err := dec.DecodeElement(&p, &el); err != nil {
			t.Fatal(err)
		}
		var n numbered
		for _, r := range p.Runs {
			n.text += r.Text
		}
		if p.Ind != nil {
			n.ind = *p.Ind
		}
		pr := p.Num
		for _, s := range styles.Styles {
			if pr == nil && s.ID == p.Style.V {
				pr = s.Num
			}
		}
		if pr == nil || pr.ID == nil || pr.ID.V == 0 {
			out = append(out, n)
			continue
		}
		inst := num.Nums[pr.ID.V-1]
		abs := num.Abstracts[inst.Abstract.V]
		c := state[abs.ID]
		if c == nil {
			c = &counters{}
			for _, l := range abs.Levels {
				c.start[l.Level] = l.Start.V
			}
			state[abs.ID] = c
		}
		if !seen[inst.ID] {
			seen[inst.ID] = true
			for _, o := range inst.Overrides {
				c.start[o.Level], c.used[o.Level] = o.Start.V, false
			}
		}
		level := pr.Level.V
		for k := 0; k <= level; k++ {
			if c.used[k] && k == level {
				c.count[k]++
			} else if !c.used[k] {
				c.count[k], c.start[k], c.used[k] = c.start[k], 1, true
			}
		}
		for k := level + 1; k < 9; k++ {
			c.used[k] = false
		}
		l := abs.Levels[level]
		n.label = regexp.MustCompile(`%[1-9]`).ReplaceAllStringFunc(l.Text.V, func(s string) string {
			k := int(s[1] - '1')
			if k > level {
				t.Errorf("level %d refers to level %d below it", level, k)
			}
			f := abs.Levels[k].Fmt.V
			if l.Legal != nil {
				f = "decimal"
			}
			v := c.count[k]
			switch f {
			case "decimal":
				return strconv.Itoa(v)
			case "decimalZero":
				return fmt.Sprintf("%02d", v)
			case "lowerLetter":
				return string(rune('a' + v - 1))
			case "upperLetter":
				return string(rune('A' + v - 1))
			case "lowerRoman":
				return [...]string{"", "i", "ii", "iii", "iv", "v", "vi"}[v]
			case "upperRoman":
				return [...]string{"", "I", "II", "III", "IV", "V", "VI"}[v]
			}
			t.Errorf("unexpected format %q", f)
			return ""
		})
		if p.Ind == nil {
			n.ind = l.Ind
		}
		out = append(out, n)
	}
}

// The counters of a document with clauses and numbered headings. The items of
// a list set the counters below them back.
const clauseCSS = `<style>
ol.c, ol.c ol { list-style: none; padding-left: 30pt }
ol.c li { position: relative }
ol.c li::before { position: absolute; left: -30pt; color: #336699 }
ol.c:not([data-continue]) { counter-reset: c1 c2 c3 }
ol.c > li { counter-increment: c1; counter-set: c2 c3 }
ol.c > li::before { content: counter(c1) "." }
ol.c > li > ol > li { counter-increment: c2; counter-set: c3 }
ol.c > li > ol > li::before { content: counter(c1) "." counter(c2) }
ol.c > li > ol > li > ol > li { counter-increment: c3 }
ol.c > li > ol > li > ol > li::before { content: "(" counter(c3, lower-alpha) ")" }
ol.c li[data-no-number] { counter-increment: none; counter-set: none }
ol.c li[data-no-number]::before { content: none }
</style>`

const headingCSS = `<style>
body { counter-reset: n1 n2 n3 }
h1 { counter-increment: n1; counter-set: n2 n3; position: relative; margin-left: 36pt }
h1::before { content: counter(n1) "."; position: absolute; left: -36pt }
h2 { counter-increment: n2; counter-set: n3 }
h2::before { content: counter(n1) "." counter(n2) " " }
p.n { counter-increment: n3 }
p.n::before { content: counter(n1) "." counter(n2) "." counter(n3) "\a0" }
.plain { counter-increment: none; counter-set: none }
.plain::before { content: none !important }
</style>`

// The text of each paragraph is the number it must have, then "|". A number
// that is text in Word is written twice.
func TestNumbersFromCounters(t *testing.T) {
	tests := []struct{ name, html string }{
		{"levels of their own", clauseCSS + `<ol class="c"><li><p>1.|</p><p>|</p><ol><li><p>1.1|</p><ol><li><p>(a)|</p></li><li><p>(b)|</p></li></ol></li><li><p>1.2|</p><ol><li>(a)|</li></ol></li></ol></li><li>2.|<ol><li>2.1|</li></ol></li></ol>`},
		{"a new list starts again", clauseCSS + `<ol class="c"><li>1.|<ol><li>1.1|</li></ol></li></ol><ol class="c"><li>1.|<ol><li>1.1|</li></ol></li></ol>`},
		{"carrying on after a paragraph", clauseCSS + `<ol class="c"><li>1.|<ol><li>1.1|</li><li>1.2|</li></ol></li></ol><p>|</p>` +
			`<ol class="c" data-continue><li data-no-number><ol><li>1.3|</li></ol></li><li>2.|<ol><li>2.1|</li></ol></li></ol>`},
		{"carrying on in another element", clauseCSS + `<div><ol class="c"><li>1.|<ol><li>1.1|</li></ol></li></ol></div><blockquote><ol class="c" data-continue><li data-no-number><ol><li>1.2|</li></ol></li><li>2.|</li></ol></blockquote>`},
		{"carrying on where CSS starts again", `<style>ol{list-style:none;counter-reset:x} li{counter-increment:x} li::before{content:counter(x) ")"}</style>` +
			`<ol><li>1)|</li></ol><p>|</p><ol data-continue><li>2)|</li></ol><ol><li>1)|</li></ol>`},
		{"starting at another number", clauseCSS + `<ol class="c" start="7"><li>7.|<ol start="3"><li>7.3|</li><li>7.4|</li></ol></li><li>8.|<ol><li>8.1|</li></ol></li></ol>`},
		{"counters()", `<style>ol{list-style:none;counter-reset:i} li::before{counter-increment:i;content:counters(i,".") " "}</style>` +
			`<ol><li>1|<ol><li>1.1|<ol><li>1.1.1|</li></ol></li><li>1.2|</li></ol></li><li>2|</li></ol><ol><li>1|</li></ol>`},
		{"a counter for each inner list", `<style>ol{list-style:none} ol.a{counter-reset:a} .a>li{counter-increment:a} .a>li::before{content:"Article " counter(a,upper-roman)} ol.b{counter-reset:b} .b>li{counter-increment:b} .b>li::before{content:"(" counter(b,lower-roman) ") "}</style>` +
			`<ol class="a"><li>Article I|<ol class="b"><li>(i)|</li><li>(ii)|</li></ol></li><li>Article II|<ol class="b"><li>(i)|</li></ol></li></ol>`},
		{"headings, with paragraphs below them", headingCSS + `<h1>1.|</h1><h2>1.1|</h2><p class="n">1.1.1|</p><p class="n">1.1.2|</p><p>|</p><h2>1.2|</h2><p class="n">1.2.1|</p><section><h1>2.|</h1><h2>2.1|</h2></section><h2>2.2|</h2><h1 class="plain">|</h1><h1>3.|</h1>`},
		{"headings, with a list below them", headingCSS + `<style>ol{list-style:none;counter-reset:k} li{counter-increment:k} li::before{content:counter(n1) "." counter(k)}</style><h1>1.|</h1><ol><li>1.1|</li><li>1.2|</li></ol><h1>2.|</h1><ol><li>2.1|</li></ol>`},
		{"a level above in another kind of number", `<style>body{counter-reset:a b} h1{counter-increment:a;counter-set:b} h1::before{content:"Article " counter(a,upper-roman) ". "} h2{counter-increment:b} h2::before{content:counter(a) "." counter(b) " "}</style><h1>Article I.|</h1><h2>1.1|</h2><h1>Article II.|</h1><h2>2.1|</h2>`},
		{"a heading that is not displayed", `<style>h2{counter-increment:sec} h2::before{content:counter(sec, upper-roman) ". "}</style><h2>I.|</h2><p>|</p><h2 style="display:none">Hidden</h2><h2>II.|</h2>`},
		{"two digits", `<style>h2{counter-increment:s} h2::before{content:"Step " counter(s,decimal-leading-zero) ": "}</style><h2>Step 01:|</h2><h2>Step 02:|</h2>`},
		{"a counter that jumps", `<style>h2{counter-increment:s} h2::before{content:counter(s) " "}</style><h2>1|</h2><h2 style="counter-set:s 5">5|</h2><h2>6|</h2>`},
		{"numbers that start at 0", `<style>body{counter-reset:s -1} h2{counter-increment:s} h2::before{content:counter(s) " "}</style><h2>0|</h2><h2>1|</h2>`},
		{"no item above", `<style>body{counter-reset:a 4 b} p{counter-increment:b} p::before{content:counter(a) "." counter(b) " "}</style><p>4.1|</p><p>4.2|</p>`},
		{"in a table", `<style>body{counter-reset:r} td p{counter-increment:r} td p::before{content:counter(r) ". "}</style><table><tr><td><p>1.|</p></td><td><p>2.|</p></td></tr><tr><td><p>3.|</p></td></tr></table>`},
		{"an empty heading", `<style>h2{counter-increment:s} h2::before{content:counter(s) " "}</style><h2>1|</h2><h2></h2><h2>3|</h2>`},
		{"mixed lists of one look", clauseCSS + `<ol class="c"><li>1.|<table><tr><td><ol class="c"><li>1.|</li><li>2.|</li></ol></td></tr></table></li><li>2.|</li></ol>`},

		// Numbers that Word cannot count stay text.
		{"a number that nothing counts", headingCSS + `<style>h3::before{content:counter(n1) " "}</style><h1>1.|</h1><h3>|1 x</h3>`},
		{"two looks of one counter", `<style>p{counter-increment:s} p::before{content:counter(s) ". "} p.b::before{content:counter(s) ") "}</style><p>1.|</p><p class="b">|2) x</p><p>3.|</p>`},
		{"a symbol", `<style>p{counter-increment:s} p::before{content:counter(s,disc) " "}</style><p>|• x</p>`},
		{"a per cent sign", `<style>p{counter-increment:s} p::before{content:counter(s) "% "}</style><p>|1% x</p>`},
		{"an attribute", `<style>p{counter-increment:s} p::before{content:attr(id) counter(s) " "}</style><p id="q">|q1 x</p>`},

		// Ordinary lists.
		{"an ordinary list that carries on", `<ol><li>1.|</li><li>2.|<ol type="a"><li>a.|</li></ol></li></ol><p>|</p><ol data-continue><li>3.|</li></ol><ol><li>1.|</li></ol>`},
		{"a kind of number in :where()", `<style>ol ol:where(:not([type])){list-style-type:lower-alpha} ol.r{list-style-type:upper-roman}</style><ol><li>1.|<ol><li>a.|</li></ol></li><li>2.|<ol type="A"><li>A.|</li></ol><ol class="r"><li>I.|</li></ol></li></ol>`},
		{"an item without a number", `<style>li.x{list-style:none;counter-increment:list-item 0}</style><ol><li>1.|</li><li class="x"><ol type="a"><li>a.|</li></ol></li><li>2.|</li><li class="x">|</li><li>3.|</li></ol>`},
		{"an item without a marker that counts", `<ol><li>1.|</li><li style="list-style:none">|</li><li>3.|</li></ol>`},
		{"@counter-style", `<style>@counter-style paren{system:extends lower-alpha;prefix:"(";suffix:") "} @counter-style roman{system:extends paren} ol{list-style:paren} ol ol{list-style-type:upper-roman}</style><ol><li>(a)|<ol><li>I.|</li></ol></li><li>(b)|</li></ol>`},
		{"@counter-style in a counter", `<style>@counter-style paren{system:extends lower-alpha;prefix:"("} p{counter-increment:s} p::before{content:counter(s,paren) " "}</style><p>a|</p><p>b|</p>`},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			for _, n := range numbers(t, tt.html) {
				want, rest, ok := strings.Cut(n.text, "|")
				if ok && rest != "" {
					if text := strings.TrimRight(want, " \t"); text == "" || !strings.HasPrefix(rest, text+" ") {
						t.Errorf("%q has the number %q as text", rest, want)
					}
					want, n.text = "", rest
				}
				if n.text != "" && n.label != want {
					t.Errorf("%q has the number %q", n.text, n.label)
				}
			}
		})
	}
}

var zero = regexp.MustCompile(`\b0\b`)

// A random document is converted twice: with the numbers as Word counts them,
// and by the rules of CSS as they are written here.
func TestNumbersOfRandomDocuments(t *testing.T) {
	for seed := range int64(300) {
		r := rand.New(rand.NewSource(seed))
		var b strings.Builder
		b.WriteString(clauseCSS + headingCSS)
		var h, c [3]int // the counters of the headings and of the lists
		step := func(n *[3]int, level int) {
			n[level]++
			for k := level + 1; k < 3; k++ {
				n[k] = 0
			}
		}
		var list func(level int, number bool)
		list = func(level int, number bool) {
			b.WriteString(`<ol`)
			if level == 0 {
				b.WriteString(` class="c"`)
				if c != [3]int{} && r.Intn(2) == 0 {
					b.WriteString(` data-continue`)
				} else {
					c = [3]int{}
					if number && r.Intn(4) == 0 {
						c[0] = r.Intn(5)
						fmt.Fprintf(&b, ` start="%d"`, c[0]+1)
					}
				}
			}
			b.WriteString(`>`)
			for i := range 1 + r.Intn(3) {
				if i == 0 && level < 2 && !number {
					b.WriteString(`<li data-no-number>`)
					list(level+1, r.Intn(3) > 0)
				} else {
					step(&c, level)
					label := [...]string{fmt.Sprintf("%d.", c[0]), fmt.Sprintf("%d.%d", c[0], c[1]), fmt.Sprintf("(%c)", 'a'+c[2]-1)}[level]
					b.WriteString(`<li><p>` + label + `|</p>`)
					if level < 2 && r.Intn(3) == 0 {
						list(level+1, r.Intn(4) > 0)
					}
				}
				b.WriteString(`</li>`)
			}
			b.WriteString(`</ol>`)
		}
		for range 12 {
			switch k := r.Intn(6); k {
			case 0, 1, 2:
				step(&h, k)
				tag := [...]string{"h1", "h2", "p"}[k]
				label := [...]string{fmt.Sprintf("%d.", h[0]), fmt.Sprintf("%d.%d", h[0], h[1]), fmt.Sprintf("%d.%d.%d", h[0], h[1], h[2])}[k]
				fmt.Fprintf(&b, `<%s class="n">%s|</%[1]s>`, tag, label)
			case 3:
				b.WriteString(`<h1 class="plain">|</h1><p>|</p>`)
			default:
				list(0, r.Intn(3) > 0)
			}
		}
		for _, n := range numbers(t, b.String()) {
			want, _, _ := strings.Cut(n.text, "|")
			// With no item above it, as in 1.0.1, a number is text, and so is
			// there twice.
			text := strings.ReplaceAll(want, " ", "")
			if half := text[:len(text)/2]; n.label == "" && half+half == text && zero.MatchString(half) {
				continue
			}
			if n.label != want {
				t.Fatalf("seed %d: %q has the number %q in\n%s", seed, n.text, n.label, b.String())
			}
		}
	}
}

// A list is indented as far as CSS says, over all its levels, and the marker
// keeps its distance to the text where there is room.
func TestListIndents(t *testing.T) {
	tests := []struct {
		name, html string
		want       []indXML
	}{
		{"no CSS", `<ul><li>a<ol><li>b</li></ol></li></ul>`, []indXML{{Left: "720", Hanging: "360"}, {Left: "1440", Hanging: "360"}}},
		{"smaller and larger", `<style>ul{margin:0;padding-left:24pt} ol{padding-left:60pt}</style><ul><li>a</li></ul><ol><li>b</li></ol>`, []indXML{{Left: "480", Hanging: "360"}, {Left: "1200", Hanging: "360"}}},
		{"no room for the marker", `<ul style="padding-left:12pt"><li>a</li></ul>`, []indXML{{Left: "240", Hanging: "240"}}},
		{"levels add up", `<style>ul{padding-inline-start:20pt} ul ul{margin-left:10pt} li{margin-left:5pt}</style><ul><li>a<ul><li>b</li></ul></li></ul>`, []indXML{{Left: "500", Hanging: "360"}, {Left: "1200", Hanging: "360"}}},
		{"no marker", `<ul style="padding-left:6pt;list-style:none"><li>a</li></ul>`, []indXML{{Left: "120"}}},
		{"no marker and no indent", `<ul style="padding:0;list-style:none"><li>a</li></ul>`, []indXML{{}}},
		{"no padding anywhere", `<style>*{margin:0;padding:0}</style><ul><li>a<ul><li>b</li></ul></li></ul>`, []indXML{{Left: "720", Hanging: "360"}, {Left: "1440", Hanging: "360"}}},
		{"right to left", `<ul dir="rtl" style="padding-right:24pt"><li>א</li></ul>`, []indXML{{Left: "480", Hanging: "360"}}},
		{"in a quote", `<blockquote><ul><li>a</li></ul></blockquote>`, []indXML{{Left: "1440", Hanging: "360"}}},
		{"a paragraph with an indent of its own", `<ul><li><p style="margin-left:20pt">a</p></li></ul>`, []indXML{{Left: "1120", Hanging: "760"}}},
		{"a number at a place of its own", clauseCSS + `<ol class="c"><li>a<ol><li>b</li></ol></li></ol>`, []indXML{{Left: "600", Hanging: "600"}, {Left: "1200", Hanging: "600"}}},
		{"a number in the line", `<style>ol{list-style:none;padding-left:10pt} li{counter-increment:n} li::before{content:counter(n) ". "}</style><ol><li>a</li></ol>`, []indXML{{Left: "200", Hanging: "0"}}},
		{"a number in the padding of a heading", `<style>h2{counter-increment:n;padding-left:30pt} h2::before{position:absolute;left:0;content:counter(n)}</style><h2>a</h2>`, []indXML{{Left: "600", Hanging: "600"}}},
		{"a first line with an indent", `<style>p{counter-increment:n;text-indent:72pt} p::before{position:absolute;left:36pt;content:counter(n)}</style><p>a</p>`, []indXML{{Left: "0", First: "720"}}},
	}
	for _, tt := range tests {
		var got []indXML
		for _, n := range numbers(t, tt.html) {
			got = append(got, n.ind)
		}
		if !reflect.DeepEqual(got, tt.want) {
			t.Errorf("%s: indents %+v, want %+v", tt.name, got, tt.want)
		}
	}
}

// Headings have their number from the style, so that a new one gets it too.
func TestNumberedHeadingStyles(t *testing.T) {
	html := headingCSS + `<nav role="doc-toc"></nav><h1>One</h1><h2>Sub</h2><h1 class="plain">Plain</h1><h1>Two</h1>`
	parts := convert(t, html, &Options{TOC: true})
	checkPackage(t, parts)
	wantInOrder(t, string(parts["word/styles.xml"]), []string{
		`w:styleId="Heading1">`, `<w:keepLines/><w:numPr><w:ilvl w:val="0"/><w:numId w:val="1"/></w:numPr><w:spacing`,
		`w:styleId="Heading2">`, `<w:keepLines/><w:numPr><w:ilvl w:val="1"/><w:numId w:val="1"/></w:numPr><w:spacing`,
	}, nil)
	wantInOrder(t, string(parts["word/numbering.xml"]), []string{
		`<w:lvl w:ilvl="0">`, `<w:pStyle w:val="Heading1"/><w:lvlText w:val="%1."/>`,
		`<w:lvl w:ilvl="1">`, `<w:pStyle w:val="Heading2"/><w:suff w:val="space"/><w:lvlText w:val="%1.%2"/>`,
	}, nil)
	wantInOrder(t, string(parts["word/document.xml"]), []string{
		`<w:t>1. One</w:t>`, `<w:t>1.1 Sub</w:t>`, `<w:t>Plain</w:t>`, `<w:t>2. Two</w:t>`, // the contents
		`<w:t>One</w:t>`, `<w:numId w:val="0"/>`, `<w:t>Plain</w:t>`,
	}, []string{`<w:numId w:val="1"/>`})

	// The styles of a reference document are not changed.
	parts = convert(t, headingCSS+`<h1>One</h1><h1 class="plain">Plain</h1>`, &Options{Reference: refDocx(t)})
	checkPackage(t, parts)
	wantInOrder(t, string(parts["word/document.xml"]), []string{`<w:numId w:val="6"/>`, `<w:t>One</w:t>`, `<w:t>Plain</w:t>`}, []string{`<w:numId w:val="0"/>`})
	wantInOrder(t, string(parts["word/numbering.xml"]), []string{`w:abstractNumId="4"`}, []string{`<w:pStyle`})
}

// A numbered heading with a border or a background stays a paragraph.
func TestNumberedBoxes(t *testing.T) {
	for _, css := range []string{"border-left:4px solid #0f766e;padding:6px 12px", "background:#eeeeee;padding:8px", "border-bottom:1px solid #cccccc"} {
		html := `<style>h2{counter-increment:s;` + css + `} h2::before{content:counter(s) ". "}</style><h2>1.|</h2><p>|</p><h2>2.|</h2>`
		if doc := body(t, html, nil); strings.Contains(doc, "<w:tbl>") || !strings.Contains(doc, "<w:pBdr>") {
			t.Errorf("%s: %s", css, doc)
		}
		for _, n := range numbers(t, html) {
			if n.label+"|" != n.text {
				t.Errorf("%s: %q has the number %q", css, n.text, n.label)
			}
		}
	}
}
