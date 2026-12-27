package dom

import (
	"math"
	"strings"
	"unicode"
	"unicode/utf8"

	"golang.org/x/net/html"

	"github.com/gomcpgo/htmltodocx/internal/model"
)

// Text measurement for table layout. The converter has no fonts, so widths
// are estimated from character classes, with proportions typical of the
// sans-serif fonts documents use. Table layout adds widthSlack to them when
// there is room: the reader may substitute a wider font than the one named,
// and a column a little too wide costs less than a word broken in the middle.

// widthSlack is the room added to text widths, as a fraction.
const widthSlack = 0.15

// runeEm returns the advance width of r as a fraction of the font size.
func runeEm(r rune) float64 {
	switch {
	case r == ' ' || r == ' ':
		return 0.28
	case strings.ContainsRune("iljI.,:;'|!`", r):
		return 0.28
	case strings.ContainsRune("frt()[]{}-/\"", r):
		return 0.36
	case r >= '0' && r <= '9':
		return 0.62
	case r == 'm' || r == 'w':
		return 0.85
	case r == 'M' || r == 'W' || r == '%' || r == '@':
		return 0.9
	case r >= 'a' && r <= 'z':
		return 0.55
	case r >= 'A' && r <= 'Z':
		return 0.7
	case r < utf8.RuneSelf:
		return 0.6
	case isWide(r):
		return 1
	}
	return 0.65
}

// isWide reports whether r is drawn a full em wide: CJK ideographs, kana,
// Hangul and full-width forms.
func isWide(r rune) bool {
	return unicode.Is(unicode.Han, r) || unicode.Is(unicode.Hiragana, r) ||
		unicode.Is(unicode.Katakana, r) || unicode.Is(unicode.Hangul, r) ||
		(r >= 0xFF00 && r <= 0xFF60)
}

// maxMeasureNodes bounds the nodes visited to measure one cell.
const maxMeasureNodes = 2000

// lineMeasure accumulates the widths of words and lines, in points.
type lineMeasure struct {
	min, max   float64 // results so far
	line, word float64 // the line and the word being measured
	space      bool    // the last character was white space
}

func (m *lineMeasure) endWord() {
	m.min = max(m.min, m.word)
	m.word = 0
}

func (m *lineMeasure) endLine() {
	m.endWord()
	m.max = max(m.max, m.line)
	m.line, m.space = 0, false
}

// text adds s, in the given style, to the current line.
func (m *lineMeasure) text(s string, st *style) {
	pt := st.emPt
	bold := st.bold == model.On || st.styleBold
	if st.caps == model.On {
		s = strings.ToUpper(s)
	}
	spacing := st.letterSpacing
	for _, r := range s {
		if r < utf8.RuneSelf && isCollapsible(byte(r)) {
			if !m.space && m.line > 0 {
				m.endWord()
				m.line += runeEm(' ') * pt
			}
			m.space = true
			continue
		}
		m.space = false
		w := runeEm(r) * pt
		if bold {
			w *= 1.07
		}
		w += spacing
		m.word += w
		m.line += w
		if r == '-' || r == '/' {
			m.endWord() // a line may break after it
		}
	}
}

// contentWidths estimates the narrowest width n's content can take without
// breaking a word (min) and the width it takes with no line breaks other
// than forced ones (max), in twips, without slack. Each text is measured in
// the style of the element holding it. unsized reports content that cannot
// be measured from the markup: a picture without a definite width, or a
// nested table.
func (c *conv) contentWidths(n *html.Node, st *style) (minW, maxW int, unsized bool) {
	var m lineMeasure
	visited := 0
	var walk func(*html.Node, *style)
	walk = func(p *html.Node, pst *style) {
		for ch := p.FirstChild; ch != nil && visited < maxMeasureNodes; ch = ch.NextSibling {
			visited++
			switch ch.Type {
			case html.TextNode:
				m.text(ch.Data, pst)
			case html.ElementNode:
				if (ch.Namespace == "" && skipTags[ch.Data]) || hasAttr(ch, "hidden") {
					continue
				}
				switch {
				case ch.Data == "br":
					m.endLine()
				case ch.Data == "img" || ch.Data == "svg":
					cst, cbx := c.computeStyle(ch, pst)
					if cbx.display == "none" {
						continue
					}
					// computeStyle reads the width attribute of an img.
					// An inline SVG supplies its own size when CSS does not.
					if ch.Data == "svg" && !cbx.hasWidth {
						cbx.width, cbx.hasWidth = attrLength(attr(ch, "width"))
					}
					w, ok := cbx.width.Points(cst.emPt, c.rootPt)
					if cbx.hasWidth && ok && w > 0 && w < 1e5*0.75 { // 100,000px in points
						m.endWord()
						m.min = max(m.min, w)
						m.line += w
					} else {
						unsized = true
					}
				case ch.Namespace != "":
				case ch.Data == "table":
					unsized = true
				default:
					cst, cbx := c.computeStyle(ch, pst)
					if cbx.display == "none" {
						continue
					}
					if isBlockLevel(ch.Data, cbx.display) {
						m.endLine()
						walk(ch, &cst)
						m.endLine()
					} else {
						walk(ch, &cst)
					}
				}
			}
		}
	}
	walk(n, st)
	m.endLine()
	return int(m.min * 20), int(m.max * 20), unsized
}

// lineNormal is a line height of normal: the font's own, which is also
// Word's single spacing.
const lineNormal = -1

// wordLine turns a CSS line height, in 240ths of the font size, into Word's
// line spacing, in 240ths of the line height of the font. A browser
// multiplies the font size, and Word the font's line height, which is larger.
func wordLine(line int, font string) int {
	switch {
	case line == lineNormal:
		return 240
	case line <= 0:
		return 0
	}
	return int(math.Round(float64(line) / fontLineHeight(font)))
}

// fontLineHeights are the line heights of common fonts, as a multiple of the
// font size: the larger of usWinAscent+usWinDescent and the hhea ascender,
// descender and line gap, over the units per em, which is the height Word
// gives a line of single spacing. Carlito and Caladea match Calibri and
// Cambria, and the Liberation fonts Arial, Times New Roman and Courier New.
var fontLineHeights = map[string]float64{
	"calibri":          1.2207,
	"carlito":          1.2207,
	"cambria":          1.1720,
	"caladea":          1.1720,
	"arial":            1.1499,
	"liberation sans":  1.1499,
	"times new roman":  1.1499,
	"liberation serif": 1.1499,
	"courier new":      1.1328,
	"liberation mono":  1.1328,
	"georgia":          1.1362,
	"verdana":          1.2153,
	"tahoma":           1.2070,
	"trebuchet ms":     1.1611,
	"roboto":           1.2002,
}

// fontLineHeight returns the line height of a font as a multiple of its
// size, and for a font not in the table the average of those that are.
func fontLineHeight(font string) float64 {
	if h, ok := fontLineHeights[strings.ToLower(font)]; ok {
		return h
	}
	return 1.17
}
