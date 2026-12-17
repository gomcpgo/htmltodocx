package dom

import "github.com/gomcpgo/htmltodocx/internal/model"

// Vertical margins (docs/margins.md). Between two paragraphs Word leaves the
// larger of the space after the first and the space before the second, as CSS
// does with margins. But a margin of CSS can also belong to an element around
// the paragraph, be negative, or meet a table, so the margins that meet
// between two blocks are recorded while the document is converted, and once a
// list of blocks is complete spaceBlocks writes the spacing.

// vmargin is a set of margins that collapse into one distance, in twips: the
// largest positive one plus the most negative one. set is false while it
// holds none.
type vmargin struct {
	pos, neg int
	set      bool
}

func (m *vmargin) add(tw int) {
	m.pos, m.neg, m.set = max(m.pos, tw), min(m.neg, tw), true
}

func (m *vmargin) join(o vmargin) {
	if o.set {
		m.add(o.pos)
		m.add(o.neg)
	}
}

func (m vmargin) size() int { return m.pos + m.neg }

// blockEdges holds the CSS margins that meet above and below a block, and
// the element that made it. ownTop and ownBottom say that the element set
// the margin itself: otherwise the spacing of the paragraph's style stands
// in for its own margin, as the browser's default margin would.
type blockEdges struct {
	top, bottom       vmargin
	owner             int
	ownTop, ownBottom bool
}

// maxSpace is the largest paragraph spacing Word offers, in twips.
const maxSpace = 31680

// startBlock numbers a block element, so that the blocks it makes can be
// told apart from those of the elements around it, and records its top
// margin, which waits for the next block added.
func (c *conv) startBlock(bc *bctx, bx *box) {
	c.blockSeq++
	bc.owner = c.blockSeq
	if bx.marginTopSet {
		c.marginTop.add(bx.marginTop)
		c.marginTopBy = bc.owner
	}
}

// endBlock gives the last block added the bottom margin of the element
// that ends. With no block before it, the margin joins those above the next.
func (c *conv) endBlock(bc *bctx, bx *box) {
	if !bx.marginBottomSet {
		return
	}
	for i := len(*c.sink) - 1; i >= 0; i-- {
		if e := c.edges[(*c.sink)[i]]; e != nil {
			e.bottom.add(bx.marginBottom)
			e.ownBottom = e.ownBottom || e.owner == bc.owner
			return
		}
	}
	c.marginTop.add(bx.marginBottom)
}

// place records the margins above a block that has just been added. A block
// moved from another list keeps what it has.
func (c *conv) place(b model.Block, owner int) {
	if c.edges[b] != nil {
		return
	}
	c.edges[b] = &blockEdges{top: c.marginTop, owner: owner, ownTop: c.marginTop.set && c.marginTopBy == owner}
	c.marginTop, c.marginTopBy = vmargin{}, 0
}

// newBlockList sets the margins waiting above the next block aside, for a
// list of blocks that is laid out on its own: a table cell, a box, a note.
// The function it returns puts them back.
func (c *conv) newBlockList() (restore func()) {
	top, by := c.marginTop, c.marginTopBy
	c.marginTop, c.marginTopBy = vmargin{}, 0
	return func() { c.marginTop, c.marginTopBy = top, by }
}

// spaceBlocks writes the spacing of a complete list of blocks. Spacers,
// which keep shaded blocks apart, are left as they are.
func (c *conv) spaceBlocks(blocks []model.Block) {
	var list []model.Block
	apart := map[int]bool{} // the blocks that come after a spacer
	for _, b := range blocks {
		if p, ok := b.(*model.Paragraph); ok && p.Props.Spacer {
			apart[len(list)] = true
		} else {
			list = append(list, b)
		}
	}
	at := func(i int) model.Block {
		if i < 0 || i >= len(list) {
			return nil
		}
		return list[i]
	}
	for i := 0; i <= len(list); i++ {
		c.spaceBetween(at(i-1), at(i), apart[i])
	}
	// A contextual style hides spacing between paragraphs of the same
	// style, so a paragraph that sets its own turns that off and states
	// both sides.
	for i, b := range list {
		p, ok := b.(*model.Paragraph)
		if !ok || !model.StyleSpacing(p.Props.Style).Contextual || !(p.Props.SpaceBeforeSet || p.Props.SpaceAfterSet) {
			continue
		}
		pp := &p.Props
		pp.NotContextual = true
		if !pp.SpaceBeforeSet {
			pp.SpaceBefore, pp.SpaceBeforeSet = styleBefore(p, at(i-1)), true
		}
		if !pp.SpaceAfterSet {
			pp.SpaceAfter, pp.SpaceAfterSet = styleAfter(p, at(i+1)), true
		}
	}
}

// spaceBetween writes the spacing between two neighbouring blocks, either of
// which may be nil at the start or end of the list. Where neither has a CSS
// margin on that side, the spacing of their styles stays as it is. apart says
// that there is a spacer between them.
func (c *conv) spaceBetween(prev, next model.Block, apart bool) {
	var bottom, top vmargin
	pe, ne := c.edges[prev], c.edges[next]
	if pe != nil {
		bottom = pe.bottom
	}
	if ne != nil {
		top = ne.top
	}
	if !bottom.set && !top.set {
		return
	}
	pp, _ := prev.(*model.Paragraph)
	np, _ := next.(*model.Paragraph)
	if pp != nil && (pe == nil || !pe.ownBottom) {
		bottom.add(styleAfter(pp, next))
	}
	if np != nil && (ne == nil || !ne.ownTop) {
		top.add(styleBefore(np, prev))
	}
	gap := bottom
	gap.join(top)
	dist := min(max(gap.size(), 0), maxSpace)
	switch {
	case pp != nil && np != nil:
		// Only a negative margin makes the distance smaller than either.
		after, before := min(max(bottom.size(), 0), dist), min(max(top.size(), 0), dist)
		if apart {
			// The spacer keeps the two spaces apart, so they add up.
			before = dist - after
		}
		setSpace(&pp.Props.SpaceAfter, &pp.Props.SpaceAfterSet, after, styleAfter(pp, next))
		setSpace(&np.Props.SpaceBefore, &np.Props.SpaceBeforeSet, before, styleBefore(np, prev))
	case pp != nil:
		// A table or rule cannot carry spacing, so the paragraph before it
		// takes all of it.
		setSpace(&pp.Props.SpaceAfter, &pp.Props.SpaceAfterSet, dist, styleAfter(pp, next))
	case np != nil:
		setSpace(&np.Props.SpaceBefore, &np.Props.SpaceBeforeSet, dist, styleBefore(np, prev))
	}
}

// setSpace sets a paragraph's spacing on one side, unless it is what the
// style gives anyway.
func setSpace(v *int, set *bool, tw, style int) {
	if tw != style || *set {
		*v, *set = tw, true
	}
}

// styleAfter and styleBefore return the space a paragraph's style leaves
// after or before it, next to the given neighbour.
func styleAfter(p *model.Paragraph, next model.Block) int {
	sp := model.StyleSpacing(p.Props.Style)
	if sp.Contextual && sameStyle(p, next) {
		return 0
	}
	return sp.After
}

func styleBefore(p *model.Paragraph, prev model.Block) int {
	sp := model.StyleSpacing(p.Props.Style)
	if sp.Contextual && sameStyle(p, prev) {
		return 0
	}
	return sp.Before
}

func sameStyle(p *model.Paragraph, b model.Block) bool {
	q, ok := b.(*model.Paragraph)
	return ok && q.Props.Style == p.Props.Style
}
