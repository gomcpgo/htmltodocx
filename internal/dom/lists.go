package dom

import (
	"strconv"
	"strings"

	"golang.org/x/net/html"

	"github.com/gomcpgo/htmltodocx/internal/css"
	"github.com/gomcpgo/htmltodocx/internal/model"
)

// The indents of a list that CSS says nothing about, in twips.
const (
	listStep    = 720 // from one level to the next
	listHanging = 360 // from the marker to the text
)

// list is a ul or ol while its items are converted.
type list struct {
	level  int
	indent int  // of the content around the list
	step   int  // the list's own margin and padding
	set    bool // CSS set the padding
	// number is that of the item converted last, and start the one the list
	// was told to begin with.
	number   int
	start    int
	hasStart bool
	// The list instance in use, what it looks like, and the number that Word
	// gave the last item.
	num    int
	format model.NumFormat
	text   string
	word   int
	// counted says that an item has shown a number made from a counter.
	counted bool
}

// plainScheme is the definition of a list whose levels all have the same
// kind of marker. text is the pattern of a number, with % for the number.
func plainScheme(format model.NumFormat, text string) model.NumScheme {
	var s model.NumScheme
	if text == "" {
		text = "%."
	}
	for i := range s.Levels {
		l := model.NumLevel{Format: format, Start: 1, Left: listStep * (i + 1), First: -listHanging}
		switch format {
		case model.NumBullet:
			l.Text = bulletGlyphs[i%3]
		case model.NumDisc:
			l.Format, l.Text = model.NumBullet, bulletGlyphs[0]
		case model.NumCircle:
			l.Format, l.Text = model.NumBullet, bulletGlyphs[1]
		case model.NumSquare:
			l.Format, l.Text = model.NumBullet, bulletGlyphs[2]
		default:
			l.Text = strings.Replace(text, "%", "%"+strconv.Itoa(i+1), 1)
		}
		s.Levels[i] = l
	}
	return s
}

var bulletGlyphs = [3]string{"•", "◦", "▪"} // bullet, white bullet, small square

// newNum returns a new instance of a list definition, whose levels go on
// counting unless Starts is changed.
func (c *conv) newNum(s *model.NumScheme) *model.NumDef {
	n := model.NumDef{ID: len(c.doc.Nums) + 1, Scheme: s}
	for i := range n.Starts {
		n.Starts[i] = -1
	}
	c.doc.Nums = append(c.doc.Nums, n)
	return &c.doc.Nums[n.ID-1]
}

// plainNum returns the instance for an item of a list with ordinary markers.
// left is the indent that CSS gives its text, or 0 for that of the level.
func (c *conv) plainNum(l *list, left int) int {
	s := plainScheme(l.format, l.text)
	if left > 0 {
		lv := &s.Levels[l.level]
		lv.Left, lv.First = left, -min(listHanging, left)
	}
	scheme := c.schemes[s]
	if scheme == nil {
		scheme = &s
		c.schemes[s] = scheme
	}
	if l.format.Ordered() {
		n := c.newNum(scheme)
		n.Starts[l.level] = l.number
		return n.ID
	}
	if c.bulletNums[scheme] == 0 {
		c.bulletNums[scheme] = c.newNum(scheme).ID
	}
	return c.bulletNums[scheme]
}

// carriesOn reports whether a list goes on counting where the one before it
// stopped. HTML has no way to say so; data-continue is what docxtohtml writes.
func carriesOn(n *html.Node) bool { return n.Data == "ol" && hasAttr(n, "data-continue") }

func (c *conv) list(n *html.Node, bc bctx, st style, bx box) {
	c.flushPara()
	c.forcePendingNum(&bc)
	c.startBlock(&bc, &bx)
	if bx.breakBefore {
		c.pendingBreak = true
	}
	l := &list{level: min(bc.listLevel+1, model.MaxListLevel), indent: bc.listIndent, step: bx.marginStart + listStep}
	if bc.listLevel < 0 {
		l.indent = bc.indent
	}
	if start := startSide(st.rtl); bx.padSet[start] {
		l.step, l.set = bx.marginStart+int(bx.pad[start]*20), true
	}
	if bc.listLevel == model.MaxListLevel {
		l.step, l.set = 0, true // Word has no deeper level
	}
	bc.listLevel = l.level
	bc.st = st
	bc.align, bc.line, bc.firstLine, bc.bidi = st.align, st.line, st.textIndent, st.rtl
	if bx.bgSet && !(bx.bg == "FFFFFF" && bc.shade == "") {
		bc.shade = bx.bg
	}
	if n.Data == "ol" {
		if v, err := strconv.Atoi(strings.TrimSpace(attr(n, "start"))); err == nil && v >= 0 && v < 1<<20 {
			l.start, l.hasStart, l.number = v, true, v-1
		}
		if hasAttr(n, "reversed") {
			c.warn("list", "reversed lists are numbered upwards")
		}
	}
	continued := c.continued
	if carriesOn(n) {
		c.continued = n
		if last := c.lastLists[l.level]; last != nil {
			l.number, l.num, l.format, l.text, l.word = last.number, last.num, last.format, last.text, last.word
			l.hasStart = false
		}
	}
	c.maybeBookmark(n, false)

	for ch := n.FirstChild; ch != nil; ch = ch.NextSibling {
		switch {
		case ch.Type == html.ElementNode && ch.Data == "li" && ch.Namespace == "":
			c.listItem(ch, bc, l)
		case ch.Type == html.ElementNode:
			c.element(ch, bc)
		case ch.Type == html.TextNode:
			c.text(ch.Data, &bc)
		}
	}
	c.flushPara()
	c.continued = continued
	if l.format.Ordered() {
		c.lastLists[l.level] = l
	}
	c.endBlock(&bc, &bx)
	if bx.breakAfter {
		c.pendingBreak = true
	}
}

func (c *conv) listItem(n *html.Node, bc bctx, l *list) {
	if hasAttr(n, "hidden") || (c.notesGone[n] && !c.inNote) {
		return
	}
	st, bx := c.computeStyle(n, &bc.st)
	if bx.display == "none" {
		return
	}
	c.flushPara()
	if bx.hasCounters() {
		c.applyCounters(n, n.Parent, &bx)
	}
	bc.depth++
	format := st.listStyle
	if format == "" {
		format = model.NumBullet
	}
	if format == model.NumNone {
		// An item without a marker that is a box or a flex or grid
		// container, such as a card in a list of cards, is laid out like
		// any block: a paragraph style and number would only get in the way.
		shade, shaded := boxShade(&bc, &bx)
		if _, drawn := boxEdges(&bx, shade, shaded); drawn || bx.layout != "" {
			bc.indent = l.indent + l.step
			if !l.set {
				bc.indent -= listStep
			}
			bc.listIndent = bc.indent + listStep
			bx.marginStart = 0
			c.block(n, bc, st, bx, blockOpts{})
			return
		}
	}

	// The indent is that of the list and of the item itself.
	start := startSide(st.rtl)
	own := bx.marginStart + int(bx.pad[start]*20)
	set, step := l.set || own > 0, l.step+own
	if step == 0 && format != model.NumNone && l.level < model.MaxListLevel {
		// "* { padding: 0 }" puts the markers of a browser outside the page.
		step, set = listStep, false
	}
	bx.marginStart = 0

	c.startBlock(&bc, &bx)
	c.enterBlock(&bc, st, bx)
	bc.indent = l.indent + step
	bc.listIndent = bc.indent
	bc.paraStyle = model.StyleListParagraph

	l.number += itemCount(&bx)
	c.maybeBookmark(n, false)
	if format != model.NumNone || !c.numbered(n, &bc, &bx, l) {
		c.marker(&bc, l, format, st.listText, set)
		c.generated(n, &bc, css.Before)
	}
	pn := c.pendingNum
	if bx.layout != "" {
		c.layoutChildren(n, bc, bx)
	} else {
		c.children(n, bc)
	}
	c.generated(n, &bc, css.After)
	c.flushPara()
	if c.pendingNum == pn {
		c.forcePendingNum(&bc)
	}
	c.pendingNum = nil
	c.endBlock(&bc, &bx)
}

// itemCount is how far an item moves the count of its list on.
func itemCount(bx *box) int {
	for _, op := range bx.counterIncrement {
		if op.Name == "list-item" {
			return op.Value
		}
	}
	return 1
}

// marker gives the next paragraph the ordinary marker of a list item, if it
// has one.
func (c *conv) marker(bc *bctx, l *list, format model.NumFormat, text string, set bool) {
	if format == model.NumNone {
		return
	}
	if l.num == 0 || format != l.format || text != l.text || format.Ordered() && l.number != l.word+1 {
		l.format, l.text = format, text
		left := 0
		if set {
			left = bc.indent
		}
		l.num = c.plainNum(l, left)
	}
	l.word = l.number
	lv := &c.doc.Nums[l.num-1].Scheme.Levels[l.level]
	c.pendingNum = &pendingNum{id: l.num, level: l.level, left: bc.indent, at: bc.indent + lv.First, implied: lv.Left == bc.indent}
}
