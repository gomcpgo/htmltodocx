package dom

import (
	"math"
	"slices"
	"strconv"
	"strings"

	"golang.org/x/net/html"

	"github.com/gomcpgo/htmltodocx/internal/css"
	"github.com/gomcpgo/htmltodocx/internal/model"
)

const (
	maxTableCols = 63 // Word's limit
	minColWidth  = 240
	cellPadding  = 216 // left plus right cell margin of the table styles
	cellPadV     = 80  // top plus bottom cell margin of the table styles
	// tightPadding is the left plus right cell margin of a table whose
	// words would not fit with the usual one.
	tightPadding = 114
)

// tcell is a cell placed on the table grid.
type tcell struct {
	n      *html.Node // nil for filler cells
	st     style
	bx     box
	row    *trow
	col    int
	span   int
	vmerge int
	origin *tcell // for continuation cells, the cell being continued
}

type trow struct {
	bx      box
	bg      string // background inherited from the row group
	cells   []*tcell
	header  bool
	allHead bool // every cell is a <th>
	height  int  // twips, from the row's own height
}

type colOcc struct {
	rem    int // rows still covered by a rowspan from above
	origin *tcell
	fresh  bool // set in the current row; do not count it down yet
}

func spanAttr(n *html.Node, key string, limit int) int {
	v, err := strconv.Atoi(strings.TrimSpace(attr(n, key)))
	if err != nil || v < 1 {
		return 1
	}
	return min(v, limit)
}

func (c *conv) table(n *html.Node, bc bctx, st style, bx box) {
	c.flushCarry(&bc)
	c.flushPara()
	c.forcePendingNum(&bc)
	if bx.breakBefore {
		c.pendingBreak = true
	}
	c.startBlock(&bc, &bx)

	// Pass 1: find the rows and place every cell on the grid.
	var head, body, foot []*trow
	var caption *html.Node
	var colLens []css.Length // declared column widths; Unit "" means none
	addCols := func(n *html.Node, pst *style) {
		_, cbx := c.computeStyle(n, pst)
		for i := spanAttr(n, "span", maxTableCols); i > 0 && len(colLens) < maxTableCols; i-- {
			var l css.Length
			if cbx.hasWidth {
				l = cbx.width
			}
			colLens = append(colLens, l)
		}
	}
	// The cellpadding attribute is padding on every cell, weaker than CSS.
	cellPad := -1.0
	if v, err := strconv.Atoi(strings.TrimSpace(attr(n, "cellpadding"))); err == nil && v >= 0 {
		cellPad = float64(min(v, maxCellPaddingPx)) * 0.75
	}
	addRow := func(tr *html.Node, pst *style, groupBg string, dst *[]*trow) {
		if hasAttr(tr, "hidden") {
			return
		}
		rst, rbx := c.computeStyle(tr, pst)
		if rbx.display == "none" {
			return
		}
		row := &trow{bx: rbx, bg: groupBg, allHead: true, height: c.heightTwips(&rbx, rst.emPt)}
		for td := tr.FirstChild; td != nil; td = td.NextSibling {
			if td.Type != html.ElementNode || (td.Data != "td" && td.Data != "th") || hasAttr(td, "hidden") {
				continue
			}
			cst, cbx := c.computeStyle(td, &rst)
			if cbx.display == "none" {
				continue
			}
			if td.Data != "th" {
				row.allHead = false
			}
			if cellPad >= 0 {
				for side := range cbx.pad {
					if !cbx.padSet[side] {
						cbx.pad[side], cbx.padSet[side] = cellPad, true
					}
				}
			}
			row.cells = append(row.cells, &tcell{n: td, st: cst, bx: cbx, row: row})
		}
		*dst = append(*dst, row)
	}
	for ch := n.FirstChild; ch != nil; ch = ch.NextSibling {
		if ch.Type != html.ElementNode {
			continue
		}
		switch ch.Data {
		case "caption":
			if caption == nil {
				caption = ch
			}
		case "colgroup":
			cols := false
			for col := ch.FirstChild; col != nil; col = col.NextSibling {
				if col.Type == html.ElementNode && col.Data == "col" {
					cols = true
					addCols(col, &st)
				}
			}
			if !cols {
				addCols(ch, &st)
			}
		case "col":
			addCols(ch, &st)
		case "thead", "tbody", "tfoot":
			gst, gbx := c.computeStyle(ch, &st)
			if gbx.display == "none" || hasAttr(ch, "hidden") {
				continue
			}
			dst := &body
			if ch.Data == "thead" {
				dst = &head
			} else if ch.Data == "tfoot" {
				dst = &foot
			}
			for tr := ch.FirstChild; tr != nil; tr = tr.NextSibling {
				if tr.Type == html.ElementNode && tr.Data == "tr" {
					addRow(tr, &gst, gbx.bg, dst)
				}
			}
		case "tr":
			addRow(ch, &st, "", &body)
		}
	}
	for _, r := range head {
		r.header = true
	}
	rows := append(append(head, body...), foot...)
	if len(head) == 0 && len(rows) > 1 && rows[0].allHead && len(rows[0].cells) > 0 {
		rows[0].header = true
	}

	ncols := c.placeCells(rows)

	if caption != nil {
		cst, cbx := c.computeStyle(caption, &st)
		if cbx.display != "none" {
			cbc := bc
			cbc.depth++
			c.block(caption, cbc, cst, cbx, blockOpts{style: model.StyleCaption, keepNext: true})
		}
	}
	if ncols == 0 {
		return
	}

	// Column widths.
	avail := max(bc.avail-bc.indent, 1440)
	t := &model.Table{Indent: bc.indent, Align: bx.tableAlign, BidiVisual: st.rtl}
	if bx.autoLeft && bx.autoRight {
		t.Align = "center"
	}
	tableW := 0
	if bx.hasWidth {
		tableW = min(c.resolveWidth(bx.width, &st, avail), avail)
	}
	t.Width = tableW
	widths, known, tight := c.columnWidths(rows, colLens, ncols, tableW, avail, &st)
	t.Cols = widths
	tableMar := model.NoMargins
	if tight {
		tableMar[model.Left], tableMar[model.Right] = tightPadding/2, tightPadding/2
	}
	cellMar, uniform := uniformCellMargins(rows)
	if uniform {
		for side, m := range cellMar {
			if m >= 0 {
				tableMar[side] = m
			}
		}
	}
	if tableMar != model.NoMargins {
		t.CellMargins = &tableMar
	}
	// sideMargin is the margin a cell ends up with on one side.
	sideMargin := func(m [4]int, side int) int {
		switch {
		case m[side] >= 0:
			return m[side]
		case tableMar[side] >= 0:
			return tableMar[side]
		case side == model.Top || side == model.Bottom:
			return cellPadV / 2
		}
		return cellPadding / 2
	}

	// Borders.
	cssBorders := bx.hasBorder()
	for _, r := range rows {
		if cssBorders {
			break
		}
		cssBorders = r.bx.hasBorder()
		for _, cell := range r.cells {
			if cell.n != nil && cell.bx.hasBorder() {
				cssBorders = true
			}
		}
	}
	cellsOff := true
	for _, r := range rows {
		for _, cell := range r.cells {
			if cell.n != nil && !cell.bx.bordersOff() {
				cellsOff = false
			}
		}
	}
	borderAttr := strings.TrimSpace(attr(n, "border"))
	switch {
	case cssBorders:
		t.Style = model.StyleTablePlain
		if bx.hasBorder() {
			t.Borders = &[4]model.Border{}
			for i := range t.Borders {
				t.Borders[i] = bx.border(i)
			}
		}
	case borderAttr == "0" || (borderAttr == "" && bx.bordersOff()) || cellsOff:
		t.Style = model.StyleTablePlain
	default:
		t.Style = model.StyleTableGrid
	}

	// Pass 2: convert the cell contents.
	for _, r := range rows {
		row := model.Row{Header: r.header, CantSplit: r.bx.avoidInside, Height: r.height}
		for _, cell := range r.cells {
			// A cell that spans rows shares its height among them.
			if cell.n != nil && cell.vmerge == model.VMergeNone {
				row.Height = max(row.Height, c.heightTwips(&cell.bx, cell.st.emPt))
			}
		}
		// A CSS height includes the cells' top and bottom margins and half
		// of their borders there, and Word's height leaves them out
		// (measured in Word 16).
		inside := 0
		for _, cell := range r.cells {
			src := cell
			if cell.origin != nil {
				src = cell.origin
			}
			mc := model.Cell{ColSpan: cell.span, VMerge: cell.vmerge}
			w, allKnown := 0, true
			for i := cell.col; i < cell.col+cell.span && i < ncols; i++ {
				w += widths[i]
				allKnown = allKnown && known[i]
			}
			if allKnown {
				mc.Width = w
			}
			own := model.NoMargins
			if src.n != nil {
				mc.Shade = firstNonEmpty(src.bx.bg, src.row.bx.bg, src.row.bg, bx.bg)
				mc.VAlign = firstNonEmpty(src.bx.valign, src.row.bx.valign)
				if cssBorders {
					mc.Borders = cellBorders(src)
				} else if t.Style == model.StyleTableGrid {
					mc.Borders = removedBorders(src)
				}
				if !uniform {
					own = cellMargins(&src.bx)
					if own != model.NoMargins {
						mc.Margins = &own
					}
				}
			}
			pad := sideMargin(own, model.Left) + sideMargin(own, model.Right)
			if cell.n != nil && cell.origin == nil {
				in := sideMargin(own, model.Top) + sideMargin(own, model.Bottom)
				if mc.Borders != nil {
					for _, side := range []int{model.Top, model.Bottom} {
						if b := mc.Borders[side]; b.Style != "" && b.Style != model.BorderNil {
							in += b.Size * 20 / 16 // half the width, from eighths of a point
						}
					}
				}
				inside = max(inside, in)
			}
			if cell.n != nil && cell.origin == nil {
				cbc := bctx{
					st:        cell.st,
					align:     cell.st.align,
					line:      cell.st.line,
					firstLine: cell.st.textIndent,
					bidi:      cell.st.rtl,
					link:      bc.link,
					listLevel: -1,
					avail:     max(w-pad, minColWidth),
					depth:     bc.depth + 3,
					tables:    bc.tables + 1,
				}
				mc.Blocks = c.cellBlocks(cell.n, cbc)
			}
			row.Cells = append(row.Cells, mc)
		}
		if row.Height > 0 {
			row.Height = max(row.Height-inside, 1)
		}
		t.Rows = append(t.Rows, row)
	}
	keepOuterBorders(t)
	c.appendBlock(t, bc.owner)
	c.endBlock(&bc, &bx)
	if bx.breakAfter {
		c.pendingBreak = true
	}
}

// heightTwips returns the height CSS or the height attribute gives an
// element, in twips, or 0 for none or a percentage.
func (c *conv) heightTwips(bx *box, emPt float64) int {
	if !bx.hasHeight {
		return 0
	}
	pt, ok := bx.height.Points(emPt, c.rootPt)
	if !ok {
		return 0
	}
	return int(math.Round(min(pt, maxRowHeight) * 20))
}

// maxRowHeight is the largest row height Word offers, in points.
const maxRowHeight = 1584

// removedBorders gives the sides on which CSS removed a cell's border in a
// table with a grid, so that the grid is not drawn there.
func removedBorders(cell *tcell) *[4]model.Border {
	var b [4]model.Border
	any := false
	for i := range b {
		if cell.bx.borderOff(i) {
			b[i].Style = model.BorderNil
			any = true
		}
	}
	if !any {
		return nil
	}
	return &b
}

func firstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if v != "" {
			return v
		}
	}
	return ""
}

// cellBorders resolves a cell's borders. A border set on the row applies to
// the top and bottom of its cells, as it does with border-collapse.
func cellBorders(cell *tcell) *[4]model.Border {
	var b [4]model.Border
	any := false
	for i := range b {
		b[i] = cell.bx.border(i)
		if b[i].Style == "" && (i == model.Top || i == model.Bottom) {
			b[i] = cell.row.bx.border(i)
		}
		any = any || b[i].Style != ""
	}
	if !any {
		return nil
	}
	return &b
}

// keepOuterBorders gives each cell on an edge of the table the table's border
// on that edge, where it is at least as wide as the cell's own. In Word a
// cell's border replaces the table's, so `td { border-bottom: 1px solid }`
// erased the bottom of a table's 2px frame. CSS draws both borders when
// they are separate and keeps the wider one when they collapse.
func keepOuterBorders(t *model.Table) {
	if t.Borders == nil {
		return
	}
	last := len(t.Rows) - 1
	for r := range t.Rows {
		cells := t.Rows[r].Cells
		for i := range cells {
			if cells[i].Borders == nil {
				continue // the cell has no borders, so Word draws the table's
			}
			b := *cells[i].Borders
			if r == 0 {
				b[model.Top] = outerBorder(t.Borders[model.Top], b[model.Top])
			}
			if r == last {
				b[model.Bottom] = outerBorder(t.Borders[model.Bottom], b[model.Bottom])
			}
			if i == 0 {
				b[model.Left] = outerBorder(t.Borders[model.Left], b[model.Left])
			}
			if i == len(cells)-1 {
				b[model.Right] = outerBorder(t.Borders[model.Right], b[model.Right])
			}
			cells[i].Borders = &b
		}
	}
}

// outerBorder picks between the table's border and a cell's on the same
// edge. A side the cell leaves empty already shows the table's border.
func outerBorder(table, cell model.Border) model.Border {
	if table.Style != "" && cell.Style != "" && table.Size >= cell.Size {
		return table
	}
	return cell
}

// maxCellPaddingPx and maxCellMargin bound cell padding: the cellpadding
// attribute in pixels, and any side's margin in twips (one inch).
const (
	maxCellPaddingPx = 96
	maxCellMargin    = 1440
)

// cellMargins returns the margins a cell's own padding asks for, in twips;
// a side without padding is -1, the table's.
func cellMargins(bx *box) [4]int {
	m := model.NoMargins
	for side, set := range bx.padSet {
		if set {
			m[side] = min(int(math.Round(bx.pad[side]*20)), maxCellMargin)
		}
	}
	return m
}

// uniformCellMargins reports whether every cell of the table has the same
// padding, and returns it. Padding shared by every cell is written once, on
// the table, which keeps files small and is how an author would set it in
// Word. Filler cells, which have no element, do not count.
func uniformCellMargins(rows []*trow) ([4]int, bool) {
	first, seen := model.NoMargins, false
	for _, r := range rows {
		for _, cell := range r.cells {
			if cell.n == nil || cell.origin != nil {
				continue
			}
			m := cellMargins(&cell.bx)
			if !seen {
				first, seen = m, true
			} else if m != first {
				return model.NoMargins, false
			}
		}
	}
	return first, seen
}

// cellBlocks converts the contents of a cell into its own list of blocks.
func (c *conv) cellBlocks(n *html.Node, bc bctx) []model.Block {
	var blocks []model.Block
	savedSink, savedNum, savedBreak := c.sink, c.pendingNum, c.pendingBreak
	c.sink, c.pendingNum, c.pendingBreak = &blocks, nil, false
	restore := c.newBlockList()
	c.maybeBookmark(n, false)
	c.children(n, bc)
	c.flushPara()
	c.spaceBlocks(blocks)
	restore()
	c.sink, c.pendingNum, c.pendingBreak = savedSink, savedNum, savedBreak
	return blocks
}

// placeCells lays the cells out on a grid, resolving colspan and rowspan. On
// return every row covers the same number of columns: cells hidden by a
// rowspan are represented by continuation cells and gaps by empty cells. It
// returns the number of columns.
func (c *conv) placeCells(rows []*trow) int {
	var occ []colOcc
	ncols := 0
	for _, r := range rows {
		placed := make([]*tcell, 0, len(r.cells))
		col := 0
		skipCovered := func() {
			for col < len(occ) && occ[col].rem > 0 {
				o := occ[col].origin
				placed = append(placed, &tcell{row: r, col: col, span: o.span, vmerge: model.VMergeContinue, origin: o})
				col += o.span
			}
		}
		for _, cell := range r.cells {
			skipCovered()
			if col >= maxTableCols {
				c.warn("table", "a table has more than 63 columns; the extra cells were dropped")
				break
			}
			span := spanAttr(cell.n, "colspan", maxTableCols-col)
			for k := 1; k < span; k++ {
				if col+k < len(occ) && occ[col+k].rem > 0 {
					span = k // a rowspan from above is in the way
					break
				}
			}
			cell.col, cell.span = col, span
			for len(occ) < col+span {
				occ = append(occ, colOcc{})
			}
			if rs := spanAttr(cell.n, "rowspan", 65534); rs > 1 {
				cell.vmerge = model.VMergeRestart
				for k := 0; k < span; k++ {
					occ[col+k] = colOcc{rem: rs - 1, origin: cell, fresh: true}
				}
			}
			placed = append(placed, cell)
			col += span
		}
		for col < len(occ) {
			skipCovered()
			if col < len(occ) {
				placed = append(placed, &tcell{row: r, col: col, span: 1})
				col++
			}
		}
		for k := range occ {
			if occ[k].fresh {
				occ[k].fresh = false
			} else if occ[k].rem > 0 {
				occ[k].rem--
			}
		}
		r.cells = placed
		ncols = max(ncols, col)
	}
	for _, r := range rows {
		col := 0
		if n := len(r.cells); n > 0 {
			col = r.cells[n-1].col + r.cells[n-1].span
		}
		for ; col < ncols; col++ {
			r.cells = append(r.cells, &tcell{row: r, col: col, span: 1})
		}
	}
	// A rowspan that runs past the last row has nothing to merge with.
	for i, r := range rows {
		for _, cell := range r.cells {
			if cell.vmerge != model.VMergeRestart {
				continue
			}
			continued := false
			if i+1 < len(rows) {
				for _, next := range rows[i+1].cells {
					if next.origin == cell {
						continued = true
					}
				}
			}
			if !continued {
				cell.vmerge = model.VMergeNone
			}
		}
	}
	return ncols
}

// resolveWidth converts a CSS width to twips. Percentages refer to avail.
func (c *conv) resolveWidth(l css.Length, st *style, avail int) int {
	if l.Unit == "%" {
		return int(float64(avail) * l.V / 100)
	}
	pt, ok := l.Points(st.emPt, c.rootPt)
	if !ok || pt <= 0 {
		return 0
	}
	return int(pt * 20)
}

// columnWidths works out a width for every column. known[i] reports whether
// column i's width is fixed: given by the document, or a share of a table
// whose width is given. tight reports that the default cell margins were
// narrowed to make room.
//
// Declared widths are kept. The other columns are sized from their content,
// as a browser's automatic table layout does: each gets at least the width
// of its longest word (its minimum), and the room left over is shared in
// proportion to how much wider each would like to be (its maximum, the
// width of its text on one line). A table without a width shrinks to its
// content.
//
// Each column is measured with its cells' own left and right padding, where
// the author set it, and the table style's margins otherwise.
//
// When the minimums do not fit, room is found in steps before any word has
// to break: narrower default cell margins (padding the author set is kept),
// then less slack on the text estimates. If even that is not enough, the
// columns that want the most room give way first, so short words in narrow
// columns stay whole.
func (c *conv) columnWidths(rows []*trow, colLens []css.Length, ncols, tableW, avail int, st *style) (widths []int, known []bool, tight bool) {
	widths = make([]int, ncols)
	known = make([]bool, ncols)
	pad := cellPadding
	// The widest left and right padding the author gave a column's cells.
	colL, colR := make([]int, ncols), make([]int, ncols)
	for i := range colL {
		colL[i], colR[i] = -1, -1
	}
	for _, r := range rows {
		for _, cell := range r.cells {
			if cell.n != nil && cell.origin == nil && cell.span == 1 {
				m := cellMargins(&cell.bx)
				colL[cell.col] = max(colL[cell.col], m[model.Left])
				colR[cell.col] = max(colR[cell.col], m[model.Right])
			}
		}
	}
	colPad := func(i int) int {
		l, r := colL[i], colR[i]
		if l < 0 {
			l = pad / 2
		}
		if r < 0 {
			r = pad / 2
		}
		return l + r
	}
	total := tableW
	if total == 0 {
		total = avail
	}
	set := func(i int, l css.Length) {
		if i < ncols && !known[i] && l.Unit != "" {
			if w := c.resolveWidth(l, st, total); w > 0 {
				widths[i], known[i] = max(w, minColWidth), true
			}
		}
	}
	for i, l := range colLens {
		set(i, l)
	}
	for _, r := range rows {
		for _, cell := range r.cells {
			if cell.n != nil && cell.origin == nil && cell.span == 1 && cell.bx.hasWidth {
				set(cell.col, cell.bx.width)
			}
		}
	}

	// Text widths of the columns still open, without margins or slack.
	textMin := make([]int, ncols)
	textMax := make([]int, ncols)
	for _, r := range rows {
		for _, cell := range r.cells {
			if cell.n == nil || cell.origin != nil || cell.span != 1 || known[cell.col] {
				continue
			}
			mn, mx, unsized := c.contentWidths(cell.n, &cell.st)
			if unsized {
				// A picture of unknown size or a nested table: give it
				// room, as the even split used to.
				mn, mx = max(mn, 1440), max(mx, total)
			}
			textMin[cell.col] = max(textMin[cell.col], mn)
			textMax[cell.col] = max(textMax[cell.col], mx)
		}
	}

	sum := 0
	var open []int
	for i := range widths {
		if known[i] {
			sum += widths[i]
		} else {
			open = append(open, i)
		}
	}
	if len(open) > 0 {
		rest := max(total-sum, minColWidth*len(open))
		mins := make([]int, ncols)
		maxs := make([]int, ncols)
		measure := func(slack float64) (sumMin, sumMax int) {
			for _, i := range open {
				mins[i] = max(int(float64(textMin[i])*(1+slack))+colPad(i), minColWidth)
				maxs[i] = max(int(float64(textMax[i])*(1+slack))+colPad(i), mins[i])
				sumMin += mins[i]
				sumMax += maxs[i]
			}
			return sumMin, sumMax
		}
		sumMin, sumMax := measure(widthSlack)
		if sumMin > rest {
			pad = tightPadding
			if sumMin, sumMax = measure(widthSlack); sumMin > rest {
				if bare, _ := measure(0); bare <= rest {
					// Give up only as much of the slack as needed.
					sumMin, sumMax = measure(widthSlack * float64(rest-bare) / float64(sumMin-bare))
				} else {
					// Some word breaks whatever is done; the long ones
					// give way and the rest keep their room.
					pad = cellPadding
					sumMin, sumMax = measure(widthSlack)
				}
			}
		}
		target := rest
		if tableW == 0 {
			target = min(rest, sumMax)
		}
		switch {
		case sumMin >= target:
			capMins(mins, open, target)
			for _, i := range open {
				widths[i] = mins[i]
			}
		case sumMax >= target:
			// Between the two: each column grows from its minimum by the
			// same fraction of the way to its maximum.
			for _, i := range open {
				widths[i] = mins[i] + int(int64(maxs[i]-mins[i])*int64(target-sumMin)/int64(sumMax-sumMin))
			}
		default:
			// Room to spare in a table with a width: share it by content.
			for _, i := range open {
				widths[i] = maxs[i] + int(int64(target-sumMax)*int64(maxs[i])/int64(sumMax))
			}
		}
		for _, i := range open {
			sum += widths[i]
			known[i] = tableW > 0
		}
	}
	if limit := max(total, minColWidth*ncols); sum > limit {
		for i := range widths {
			widths[i] = max(widths[i]*limit/sum, 1)
		}
	}
	return widths, known, pad == tightPadding
}

// capMins lowers the largest of the open columns' minimum widths until they
// add up to target, never below minColWidth.
func capMins(mins []int, open []int, target int) {
	sorted := make([]int, len(open))
	for k, i := range open {
		sorted[k] = mins[i]
	}
	slices.Sort(sorted)
	limit, rest := sorted[len(sorted)-1], target
	for k, m := range sorted {
		share := rest / (len(sorted) - k)
		if m > share {
			limit = share
			break
		}
		rest -= m
	}
	limit = max(limit, minColWidth)
	for _, i := range open {
		mins[i] = min(mins[i], limit)
	}
}
