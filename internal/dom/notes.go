package dom

import (
	"strconv"
	"strings"

	"golang.org/x/net/html"

	"github.com/gomcpgo/htmltodocx/internal/model"
)

// Footnotes. HTML has no footnote element; Markdown converters write a
// reference as a link to a list item in a notes section at the end, marked
// with the DPUB-ARIA roles or with their own classes:
//
//	reference  <a role="doc-noteref" href="#fn1">, a.footnote-ref,
//	           a[data-footnote-ref], a[rel=footnote], sup.footnote-ref > a
//	section    [role=doc-endnotes], .footnotes, .footnote, [data-footnotes]
//	note       an <li> (or [role=doc-endnote], [role=doc-footnote]) in it
//	back link  [role=doc-backlink], a.footnote-back, a.footnote-backref,
//	           a.reversefootnote, a[data-footnote-backref]
//
// Each note becomes a Word footnote at its first reference, and the
// reference's own text (the number) is dropped, since Word numbers footnotes
// itself. Back links are dropped. A note that is referred to again gets a
// superscript number that links to the first reference: Word cannot show one
// footnote in two places. Notes that are referred to leave the body; notes
// nobody refers to stay where they are, and so does the whole section if any
// of its notes stays. A reference inside a note is kept as plain text.

// noteInfo is a note that references can point at.
type noteInfo struct {
	n         *html.Node
	container *html.Node
	refs      int // references outside notes sections, found by the prepass
	fn        *model.Footnote
}

// findNotes finds the notes and counts the references to them. It runs
// once, before conversion, and is linear in the size of the tree.
func (c *conv) findNotes(root *html.Node) {
	containerOf := map[*html.Node]*html.Node{}
	var refs []*html.Node
	walkTree(root, func(n *html.Node) bool {
		if n.Type != html.ElementNode {
			return true
		}
		switch n.Data {
		case "script", "template", "style", "title":
			return false
		}
		cont := containerOf[n.Parent]
		if cont == nil && isNotesSection(n) {
			cont = n
		}
		if cont != nil {
			containerOf[n] = cont
		}
		switch {
		case cont != nil && cont != n && isNoteElement(n):
			if id := attr(n, "id"); id != "" && c.notes[id] == nil {
				if c.notes == nil {
					c.notes = map[string]*noteInfo{}
				}
				c.notes[id] = &noteInfo{n: n, container: cont}
			}
		case cont == nil && isNoteRef(n):
			refs = append(refs, n)
		}
		return true
	})
	if c.notes == nil {
		return
	}
	c.noteRefs = map[*html.Node]*noteInfo{}
	for _, r := range refs {
		if ni := c.notes[fragmentID(strings.TrimSpace(attr(r, "href")))]; ni != nil {
			ni.refs++
			c.noteRefs[r] = ni
		}
	}
	// A section goes when every note in it is referred to.
	used := map[*html.Node]bool{}
	for _, ni := range c.notes {
		if ok, seen := used[ni.container]; !seen || ok {
			used[ni.container] = ni.refs > 0
		}
	}
	c.notesGone = map[*html.Node]bool{}
	for cont, ok := range used {
		if ok {
			c.notesGone[cont] = true
		}
	}
	for _, ni := range c.notes {
		if ni.refs > 0 {
			c.notesGone[ni.n] = true
		}
	}
}

func hasToken(list, tok string) bool {
	for _, f := range strings.Fields(list) {
		if strings.EqualFold(f, tok) {
			return true
		}
	}
	return false
}

func isNotesSection(n *html.Node) bool {
	switch n.Data {
	case "section", "div", "aside", "footer", "ol", "ul", "nav":
	default:
		return false
	}
	cls := attr(n, "class")
	return hasToken(attr(n, "role"), "doc-endnotes") || hasToken(cls, "footnotes") ||
		hasToken(cls, "footnote") || hasAttr(n, "data-footnotes")
}

func isNoteElement(n *html.Node) bool {
	role := attr(n, "role")
	return n.Data == "li" || hasToken(role, "doc-endnote") || hasToken(role, "doc-footnote")
}

// isNoteRef reports whether n is a link marked as a footnote reference.
func isNoteRef(n *html.Node) bool {
	if n.Data != "a" {
		return false
	}
	if href := strings.TrimSpace(attr(n, "href")); len(href) < 2 || href[0] != '#' {
		return false
	}
	if hasToken(attr(n, "role"), "doc-noteref") || hasToken(attr(n, "class"), "footnote-ref") ||
		hasAttr(n, "data-footnote-ref") || hasToken(attr(n, "rel"), "footnote") {
		return true
	}
	p := n.Parent
	return p != nil && p.Type == html.ElementNode && p.Data == "sup" && hasToken(attr(p, "class"), "footnote-ref")
}

// isBackLink reports whether n is a link from a note back to its reference.
func isBackLink(n *html.Node) bool {
	if n.Data != "a" {
		return false
	}
	cls := attr(n, "class")
	return hasToken(attr(n, "role"), "doc-backlink") || hasToken(cls, "footnote-back") ||
		hasToken(cls, "footnote-backref") || hasToken(cls, "reversefootnote") ||
		hasAttr(n, "data-footnote-backref")
}

// noteBookmark names the bookmark on a note's first reference, which later
// references link to. Names starting with an underscore are hidden in Word.
func noteBookmark(id int) string { return "_Note" + strconv.Itoa(id) }

// noteRef handles a footnote reference, one that findNotes found outside the
// notes sections with a note as its target.
func (c *conv) noteRef(n *html.Node, ni *noteInfo, bc bctx, st style) {
	c.ensurePara(&bc)
	if ni.fn != nil {
		// Referred to again: the note's number, linking to the first
		// reference.
		bc.st = st
		bc.st.vert = model.VertSuper
		bc.link = &linkRef{anchor: noteBookmark(ni.fn.ID)}
		c.addText(strconv.Itoa(ni.fn.ID), &bc, true)
		c.para.lastSpace = false
		return
	}
	ni.fn = &model.Footnote{ID: len(c.doc.Footnotes) + 1}
	c.doc.Footnotes = append(c.doc.Footnotes, ni.fn)
	if ni.refs > 1 {
		c.para.items = append(c.para.items, item{kind: itemBookmark, text: []byte(noteBookmark(ni.fn.ID))})
	}
	c.para.items = append(c.para.items, item{kind: itemNoteRef, note: ni.fn.ID, link: bc.link})
	c.para.lastSpace = false
	ni.fn.Blocks = c.noteBlocks(ni.n, bc, model.StyleFootnoteText)
}

// noteBlocks converts the content of a note, a header or a footer into its
// own list of blocks, in a paragraph style, setting aside the paragraph being
// built.
func (c *conv) noteBlocks(n *html.Node, bc bctx, paraStyle string) []model.Block {
	var blocks []model.Block
	sink, para, num, brk, bms, carry, space := c.sink, c.para, c.pendingNum, c.pendingBreak, c.pendingBookmarks, c.carry, c.spaceBefore
	c.sink, c.para, c.pendingNum, c.pendingBreak, c.pendingBookmarks, c.carry, c.spaceBefore = &blocks, nil, nil, false, nil, nil, false
	c.inNote = true
	restore := c.newBlockList()
	nbc := bctx{
		st:        style{emPt: model.BaseSizePt},
		listLevel: -1,
		avail:     c.opt.TextWidth,
		paraStyle: paraStyle,
		depth:     bc.depth,
	}
	c.children(n, nbc)
	c.flushPara()
	if len(c.pendingBookmarks) > 0 {
		c.ensurePara(&nbc)
		c.para.force = true
		c.flushPara()
	}
	c.spaceBlocks(blocks)
	restore()
	c.inNote = false
	c.sink, c.para, c.pendingNum, c.pendingBreak, c.pendingBookmarks, c.carry, c.spaceBefore = sink, para, num, brk, bms, carry, space
	return blocks
}
