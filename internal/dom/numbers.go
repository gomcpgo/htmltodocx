package dom

import (
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"

	"golang.org/x/net/html"

	"github.com/gomcpgo/htmltodocx/internal/css"
	"github.com/gomcpgo/htmltodocx/internal/model"
)

// Numbers made with CSS counters, such as 4.2 and (a), become the numbering of
// Word. While the document is converted, the ::before of a list item, heading
// or paragraph that shows such a number is kept as a mark. At the end number
// makes list definitions of the marks that belong together.

// maxNumberText is the length of a number that Word accepts, in characters.
const maxNumberText = 31

// slot is the place of a counter among those of its name that are in scope,
// 0 for the outermost. Counters at the same place count the same level.
type slot struct {
	name  string
	depth int
}

// markPart is one counter in a number, with the text in front of it.
type markPart struct {
	text   string
	slot   slot
	id     int // of the counter
	format model.NumFormat
	value  int
}

// mark is the number of one paragraph.
type mark struct {
	parts  []markPart // the last is the counter that counts the paragraph
	tail   string     // the text after the last counter
	above  *markPart  // the number of the list item around this one, or nil
	label  string     // the whole, as text
	props  model.RunProps
	suffix string
	// A number beside the text stands at, where the text does not begin.
	beside bool
	at     int
	text   int // where the first line of text begins, from the indent
}

// own is the counter that counts the paragraph.
func (m *mark) own() *markPart { return &m.parts[len(m.parts)-1] }

// place puts the number into the first line of its paragraph.
func (m *mark) place(p *model.ParaProps) {
	m.text = p.FirstLine
	if first := m.at - p.IndentLeft; m.beside && first < m.text {
		p.FirstLine = first
	} else if m.beside {
		m.beside, m.suffix = false, "space" // no room
	}
}

// tab is the tab stop that the first line of text needs, or 0.
func (m *mark) tab(p *model.ParaProps) int {
	if !m.beside || m.text == 0 {
		return 0
	}
	return max(0, p.IndentLeft+m.text)
}

var counterFormats = map[string]model.NumFormat{
	"": model.NumDecimal, "decimal": model.NumDecimal, "decimal-leading-zero": model.NumDecimalZero,
	"lower-alpha": model.NumLowerLetter, "lower-latin": model.NumLowerLetter,
	"upper-alpha": model.NumUpperLetter, "upper-latin": model.NumUpperLetter,
	"lower-roman": model.NumLowerRoman, "upper-roman": model.NumUpperRoman,
}

// numbered gives the next paragraph the number that the ::before of n shows,
// and reports whether it has one that Word can count: text and counters, of
// which the last goes up by one with n. bc and bx are those inside n, and l
// is the list of an item, or nil.
func (c *conv) numbered(n *html.Node, bc *bctx, bx *box, l *list) bool {
	if l == nil && n.Data != "p" && headingLevel(n.Data) == 0 {
		return false
	}
	if c.pendingNum != nil || c.para != nil || c.inNote || bx.layout != "" {
		return false
	}
	st, pb, items := c.pseudo(n, bc, css.Before)
	if pb.display == "block" || st.lower || len(items) == 0 {
		return false
	}
	last := -1
	for i, it := range items {
		switch it.Kind {
		case css.ContentText:
			if strings.Contains(it.Text, "%") || st.ws == wsPre && strings.ContainsAny(it.Text, "\n\t") {
				return false
			}
		case css.ContentCounter, css.ContentCounters:
			if counterFormats[c.counterStyle(it.Style)] == "" || strings.Contains(it.Text, "%") {
				return false
			}
			last = i
		default:
			return false
		}
	}
	if last < 0 {
		return false
	}
	step := 0
	for _, op := range slices.Concat(bx.counterIncrement, pb.counterIncrement) {
		if op.Name == items[last].Name {
			step += op.Value
		}
	}
	if step != 1 {
		return false
	}

	// From here on n has its number, as a mark or as text.
	c.applyCounters(n, n, &pb)
	own := c.innermost(items[last].Name, n, n)
	if l != nil && l.hasStart && !l.counted {
		own.value = l.start
	}
	if l != nil {
		l.counted = true
	}
	m := &mark{label: c.contentText(n, items)}
	var text strings.Builder
	for _, it := range items {
		if it.Kind == css.ContentText {
			text.WriteString(it.Text)
			continue
		}
		c.innermost(it.Name, n, n)
		live := c.counters[it.Name]
		first := len(live) - 1
		if it.Kind == css.ContentCounters {
			first = max(0, len(live)-model.NumLevels-1)
		}
		for i := first; i < len(live); i++ {
			if i > first {
				text.WriteString(it.Text)
			}
			m.parts = append(m.parts, markPart{text.String(), slot{it.Name, i}, live[i].id, counterFormats[c.counterStyle(it.Style)], live[i].value})
			text.Reset()
		}
	}
	m.tail = text.String()

	pbc := *bc
	pbc.st = st
	m.props = c.runProps(&pbc)
	m.props.Style, m.props.Lang = "", ""
	m.tidy()
	if l != nil {
		m.above, bc.above = bc.above, m.own()
	}
	// Where the number stands: as CSS says, or in the text.
	pad := int(bx.pad[startSide(bc.bidi)] * 20)
	if l == nil && pb.absolute {
		shade, shaded := boxShade(bc, bx)
		if _, drawn := boxEdges(bx, shade, shaded); !drawn {
			bc.indent += pad // the room for the number
		}
	}
	m.beside = pb.absolute
	m.at = bc.indent - listHanging
	if pb.insetSet {
		m.at = bc.indent - pad + pb.inset
	}
	c.pendingNum = &pendingNum{mark: m}
	return true
}

// tidy collapses white space and finds what separates the number from the
// text after it.
func (m *mark) tidy() {
	const spaces = " \u00a0\u2002\u2003"
	collapse := func(s string) string {
		var b strings.Builder
		for i := 0; i < len(s); i++ {
			if !isCollapsible(s[i]) {
				b.WriteByte(s[i])
			} else if i == 0 || !isCollapsible(s[i-1]) {
				b.WriteByte(' ')
			}
		}
		return b.String()
	}
	for i := range m.parts {
		m.parts[i].text = collapse(m.parts[i].text)
	}
	m.parts[0].text = strings.TrimLeft(m.parts[0].text, " ")
	tail := collapse(m.tail)
	m.tail = strings.TrimRight(tail, spaces)
	m.label = strings.Trim(collapse(m.label), spaces)
	if m.suffix = "nothing"; m.tail != tail {
		m.suffix = "space"
	}
}

// family is the marks whose counters belong together, and so are the levels
// of one list in Word.
type family struct {
	marks []*model.Paragraph
	first int // the place of the first in the document
	last  int
}

// number gives the marked paragraphs their numbers.
func (c *conv) number() {
	if len(c.marks) == 0 {
		return
	}
	var order []*model.Paragraph
	headings := map[string][]*model.Paragraph{}
	var walk func([]model.Block)
	walk = func(blocks []model.Block) {
		for _, b := range blocks {
			switch v := b.(type) {
			case *model.Paragraph:
				if c.marks[v] != nil {
					order = append(order, v)
				}
				if strings.HasPrefix(v.Props.Style, model.StyleHeadingPrefix) {
					headings[v.Props.Style] = append(headings[v.Props.Style], v)
				}
			case *model.Table:
				for _, r := range v.Rows {
					for _, cell := range r.Cells {
						walk(cell.Blocks)
					}
				}
			}
		}
	}
	walk(c.doc.Blocks)

	// Counters belong together when one number shows them, or when the items
	// of one are inside those of the other.
	parent := make([]int, c.counterSeq+1)
	for i := range parent {
		parent[i] = i
	}
	root := func(i int) int {
		for parent[i] != i {
			parent[i] = parent[parent[i]]
			i = parent[i]
		}
		return i
	}
	for _, p := range order {
		m := c.marks[p]
		for i := range m.parts {
			parent[root(m.parts[i].id)] = root(m.own().id)
		}
		if m.above != nil {
			parent[root(m.above.id)] = root(m.own().id)
		}
	}
	families := map[int]*family{}
	var list []*family
	for i, p := range order {
		r := root(c.marks[p].own().id)
		f := families[r]
		if f == nil {
			f = &family{first: i}
			families[r] = f
			list = append(list, f)
		}
		f.marks, f.last = append(f.marks, p), i
	}
	// A definition is shared by lists that look the same, as far as their
	// levels go, and follow each other. Word counts for the definition, so
	// lists that are mixed need one each.
	type use struct {
		scheme *model.NumScheme
		last   int
	}
	used := map[model.NumLevel]*use{}
	for _, f := range list {
		levels, scheme := c.levels(f)
		if scheme == nil {
			for _, p := range f.marks {
				c.asText(p)
			}
			continue
		}
		u := used[scheme.Levels[0]]
		// A list that begins below its first level cannot start that again.
		below := levels[c.marks[f.marks[0]].own().slot] > 0
		if u == nil || below || u.last > f.first || !join(u.scheme, scheme) {
			u = &use{scheme: scheme}
			used[scheme.Levels[0]] = u
		}
		u.last = f.last
		c.count(f, levels, u.scheme)
	}
	c.numberStyles(headings)
}

// join adds the levels of b that a lacks to a, unless they differ in one that
// both have.
func join(a, b *model.NumScheme) bool {
	for i, l := range b.Levels {
		if l.Format != "" && a.Levels[i].Format != "" && l != a.Levels[i] {
			return false
		}
	}
	for i, l := range b.Levels {
		if l.Format != "" {
			a.Levels[i] = l
		}
	}
	return true
}

// levels finds the level of each counter of a family, and what it looks
// like, from the first paragraph it counts. scheme is nil if Word cannot
// have such a list.
func (c *conv) levels(f *family) (map[slot]int, *model.NumScheme) {
	// A counter is above the one that is shown after it, and above the one
	// that counts the items inside its own.
	var slots []slot
	above := map[[2]slot]bool{}
	add := func(s slot) {
		if !slices.Contains(slots, s) {
			slots = append(slots, s)
		}
	}
	for _, p := range f.marks {
		m := c.marks[p]
		if m.above != nil {
			add(m.above.slot)
			above[[2]slot{m.above.slot, m.own().slot}] = true
		}
		for i := range m.parts {
			add(m.parts[i].slot)
			if i > 0 {
				above[[2]slot{m.parts[i-1].slot, m.parts[i].slot}] = true
			}
		}
		if len(slots) > model.NumLevels {
			return nil, nil
		}
	}
	levels := map[slot]int{}
	for len(levels) < len(slots) {
		next := slices.IndexFunc(slots, func(s slot) bool {
			if _, done := levels[s]; done {
				return false
			}
			return !slices.ContainsFunc(slots, func(o slot) bool {
				_, done := levels[o]
				return !done && above[[2]slot{o, s}]
			})
		})
		if next < 0 {
			return nil, nil // each is above the other
		}
		levels[slots[next]] = len(levels)
	}

	scheme := &model.NumScheme{Multi: true}
	for _, p := range f.marks {
		m := c.marks[p]
		if lv := &scheme.Levels[levels[m.own().slot]]; lv.Format == "" {
			*lv = model.NumLevel{
				Format: m.own().format, Start: 1, Text: m.pattern(levels), Legal: m.legal(), Suffix: m.suffix,
				Left: p.Props.IndentLeft, First: p.Props.FirstLine, Tab: m.tab(&p.Props), Props: m.props,
			}
			if m.beside {
				lv.Suffix = ""
			}
		}
	}
	// Levels that only appear in the numbers of others.
	for _, p := range f.marks {
		for _, part := range c.marks[p].parts {
			if lv := &scheme.Levels[levels[part.slot]]; lv.Format == "" {
				*lv = model.NumLevel{Format: part.format, Start: 1, Text: "%" + strconv.Itoa(levels[part.slot]+1) + "."}
			}
		}
	}
	// Word counts a level above the first paragraph as if it had an item.
	first := c.marks[f.marks[0]]
	for _, part := range first.parts[:len(first.parts)-1] {
		if levels[part.slot] == 0 && part.value >= 0 {
			scheme.Levels[0].Start = part.value
		}
	}
	for i := range scheme.Levels {
		// Legal is only needed where a level above has another kind of number.
		lv := &scheme.Levels[i]
		lv.Legal = lv.Legal && slices.ContainsFunc(scheme.Levels[:i], func(above model.NumLevel) bool {
			return above.Format != model.NumDecimal
		})
	}
	return levels, scheme
}

// pattern is the number with %1 and so on for the levels.
func (m *mark) pattern(levels map[slot]int) string {
	var b strings.Builder
	for _, part := range m.parts {
		b.WriteString(part.text + "%" + strconv.Itoa(levels[part.slot]+1))
	}
	return b.String() + m.tail
}

// legal reports whether all counters of the number are decimal. Word then
// writes the levels above in decimal too, whatever their own numbers are.
func (m *mark) legal() bool {
	return !slices.ContainsFunc(m.parts, func(p markPart) bool { return p.format != model.NumDecimal })
}

// count goes through the paragraphs of a family as Word does, and starts the
// list again wherever Word would come to another number than CSS. A paragraph
// whose number Word cannot show has it as text.
func (c *conv) count(f *family, levels map[slot]int, scheme *model.NumScheme) {
	// For each level its number, whether it has one since a level above it
	// was used, and the number it starts from then.
	type state struct {
		number, start [model.NumLevels]int
		used          [model.NumLevels]bool
	}
	var now state
	for i := range now.start {
		now.start[i] = scheme.Levels[i].Start
	}
	after := func(s state, level int) state {
		for k := range level {
			if !s.used[k] {
				s.number[k], s.start[k], s.used[k] = s.start[k], 1, true
			}
		}
		if s.used[level] {
			s.number[level]++
		} else {
			s.number[level], s.start[level], s.used[level] = s.start[level], 1, true
		}
		for k := level + 1; k < model.NumLevels; k++ {
			s.used[k] = false
		}
		return s
	}
	id := 0
	for _, p := range f.marks {
		m := c.marks[p]
		level := levels[m.own().slot]
		lv := &scheme.Levels[level]
		ok := lv.Text == m.pattern(levels) && utf8.RuneCountInString(m.label) <= maxNumberText
		for _, part := range m.parts {
			above := scheme.Levels[levels[part.slot]].Format
			ok = ok && part.value >= 0 && (part.value > 0 || part.format == model.NumDecimal) && (part.format == above || lv.Legal)
		}
		starts := map[int]int{}
		if ok {
			next := after(now, level)
			for _, part := range m.parts {
				if k := levels[part.slot]; next.number[k] != part.value {
					// Programs differ in what they show when a level above
					// starts again without an item of its own.
					starts[k] = part.value
					ok = ok && k == level
				}
			}
		}
		if !ok {
			c.asText(p)
			continue
		}
		if id == 0 || len(starts) > 0 {
			n := c.newNum(scheme)
			for k := range scheme.Levels {
				if v, again := starts[k]; again {
					n.Starts[k], now.start[k], now.used[k] = v, v, false
				} else if id == 0 && scheme.Levels[k].Format != "" {
					n.Starts[k] = scheme.Levels[k].Start
				}
			}
			id = n.ID
		}
		now = after(now, level)
		pp := &p.Props
		pp.Num = &model.NumRef{ID: id, Level: level, Label: m.label}
		tab := m.tab(pp)
		if pp.IndentLeft == lv.Left && pp.FirstLine == lv.First && tab == lv.Tab {
			pp.IndentLeft, pp.FirstLine = 0, 0
			continue
		}
		pp.Num.Indented = true
		c.addTab(pp, tab)
	}
}

func (c *conv) addTab(p *model.ParaProps, tab int) {
	if tab > 0 {
		p.Tabs = append([]model.TabStop{{Pos: tab, Align: "left"}}, p.Tabs...)
	}
}

// asText writes the number of a paragraph as text in front of its own.
func (c *conv) asText(p *model.Paragraph) {
	m := c.marks[p]
	text := m.label
	switch {
	case m.beside:
		text += "\t"
		c.addTab(&p.Props, m.tab(&p.Props))
	case m.suffix == "space":
		text += " "
	}
	p.Props.Num = nil
	p.Inlines = append([]model.Inline{&model.Text{Text: text, Props: m.props}}, p.Inlines...)
}

// numberStyles ties the number that most headings of a level have to their
// style, so that a new heading gets one in Word. The others then say that
// they have none.
func (c *conv) numberStyles(headings map[string][]*model.Paragraph) {
	c.doc.StyleNums = map[string]model.NumRef{}
	for i := 1; i <= 6; i++ {
		style := model.StyleHeadingPrefix + strconv.Itoa(i)
		type level struct {
			scheme *model.NumScheme
			level  int
		}
		have := map[level]int{}
		var most level
		for _, p := range headings[style] {
			if num := p.Props.Num; num != nil && c.marks[p] != nil {
				l := level{c.doc.Nums[num.ID-1].Scheme, num.Level}
				if have[l]++; have[l] > have[most] {
					most = l
				}
			}
		}
		if have[most]*2 <= len(headings[style]) || have[most] == 0 || most.scheme.Levels[most.level].Style != "" {
			continue
		}
		most.scheme.Levels[most.level].Style = style
		id := 0
		for _, p := range headings[style] {
			num := p.Props.Num
			if num == nil {
				p.Props.Num = &model.NumRef{}
				continue
			}
			if id == 0 && c.doc.Nums[num.ID-1].Scheme == most.scheme && num.Level == most.level {
				id = num.ID
				c.doc.StyleNums[style] = model.NumRef{ID: id, Level: num.Level}
			}
			num.Style = num.ID == id && num.Level == most.level
		}
	}
}
