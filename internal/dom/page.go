package dom

import (
	"math"
	"strings"

	"github.com/gomcpgo/htmltodocx/internal/css"
	"github.com/gomcpgo/htmltodocx/internal/model"
)

// Page sizes named by the CSS Paged Media specification, in portrait, in
// millimetres or inches as they are defined.
var pageSizes = map[string][2]float64{ // width, height in points
	"a5":     {mmPt(148), mmPt(210)},
	"a4":     {mmPt(210), mmPt(297)},
	"a3":     {mmPt(297), mmPt(420)},
	"b5":     {mmPt(176), mmPt(250)},
	"b4":     {mmPt(250), mmPt(353)},
	"jis-b5": {mmPt(182), mmPt(257)},
	"jis-b4": {mmPt(257), mmPt(364)},
	"letter": {8.5 * 72, 11 * 72},
	"legal":  {8.5 * 72, 14 * 72},
	"ledger": {11 * 72, 17 * 72},
}

func mmPt(mm float64) float64 { return mm * 72 / 25.4 }

// Bounds of a page side, in twips: one inch, and the 22 inches Word allows.
const (
	minPageSide = 1440
	maxPageSide = 31680
)

// pageCSS reads the document's @page rules: size and margins. Only lengths
// in absolute units are taken, since a page has no font size or containing
// block for em or % to refer to. What is dropped is reported.
func (c *conv) pageCSS() model.PageCSS {
	p := model.PageCSS{Margins: [4]int{-1, -1, -1, -1}}
	if c.sheet == nil {
		return p
	}
	if c.sheet.PageRulesSkipped() > 0 {
		c.warn("page", "@page rules for some pages only (:first, :left, :right or named pages) were ignored")
	}
	for _, d := range c.sheet.PageDecls() {
		val := strings.ToLower(strings.TrimSpace(d.Value))
		switch d.Prop {
		case "size":
			if !c.pageSize(&p, val) {
				c.warn("page", "@page size "+shorten(d.Value)+" was ignored")
			}
		case "margin":
			v, ok := expand4(css.Fields(val))
			if !ok {
				c.warn("page", "@page margin "+shorten(d.Value)+" was ignored")
				continue
			}
			for side, s := range v {
				c.pageMargin(&p, side, s)
			}
		case "margin-top":
			c.pageMargin(&p, model.Top, val)
		case "margin-right":
			c.pageMargin(&p, model.Right, val)
		case "margin-bottom":
			c.pageMargin(&p, model.Bottom, val)
		case "margin-left":
			c.pageMargin(&p, model.Left, val)
		}
	}
	return p
}

// pageSize applies a size declaration: "auto", an orientation, a named size
// with or without an orientation, or one or two lengths.
func (c *conv) pageSize(p *model.PageCSS, val string) bool {
	f := css.Fields(val)
	if len(f) == 0 || len(f) > 2 {
		return false
	}
	if len(f) == 1 && f[0] == "auto" {
		p.Width, p.Height, p.Orientation = 0, 0, ""
		return true
	}
	var w, h float64
	orient := ""
	var lengths []float64
	for _, t := range f {
		switch {
		case t == "portrait" || t == "landscape":
			if orient != "" {
				return false
			}
			orient = t
		case pageSizes[t] != [2]float64{}:
			if w != 0 || len(lengths) > 0 {
				return false
			}
			w, h = pageSizes[t][0], pageSizes[t][1]
		default:
			pt, ok := absolutePoints(t)
			if !ok || pt <= 0 || w != 0 || orient != "" {
				return false
			}
			lengths = append(lengths, pt)
		}
	}
	switch len(lengths) {
	case 1:
		w, h = lengths[0], lengths[0]
	case 2:
		w, h = lengths[0], lengths[1]
	}
	if w > 0 {
		// A named size with landscape turns the page; two lengths say
		// exactly which way round it is.
		if orient == "landscape" && w < h || orient == "portrait" && w > h {
			w, h = h, w
		}
		p.Width = clampTwips(w, minPageSide, maxPageSide)
		p.Height = clampTwips(h, minPageSide, maxPageSide)
		if orient == "" && len(lengths) == 2 && w > h {
			orient = "landscape"
		}
	}
	p.Orientation = orient
	return true
}

func (c *conv) pageMargin(p *model.PageCSS, side int, val string) {
	if val == "auto" {
		return
	}
	pt, ok := absolutePoints(val)
	if !ok || pt < 0 {
		c.warn("page", "@page margin "+shorten(val)+" was ignored")
		return
	}
	p.Margins[side] = clampTwips(pt, 0, maxPageSide)
}

// absolutePoints converts a length in an absolute unit (px, pt, pc, in, cm,
// mm, Q) or a bare 0 to points.
func absolutePoints(s string) (float64, bool) {
	l, ok := css.ParseLength(s)
	if !ok {
		return 0, false
	}
	switch l.Unit {
	case "em", "rem", "ex", "ch", "%":
		return 0, false
	}
	return l.Points(0, 0)
}

// clampTwips converts points to twips within [lo, hi]. It clamps before
// converting, since converting a huge float to int is undefined.
func clampTwips(pt float64, lo, hi int) int {
	tw := math.Round(pt * 20)
	if !(tw >= float64(lo)) { // also catches NaN
		return lo
	}
	if tw > float64(hi) {
		return hi
	}
	return int(tw)
}
