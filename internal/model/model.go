// Package model is the intermediate document model that sits between the HTML
// reader (internal/dom) and the OOXML writer (internal/ooxml).
//
// The model is layout-free: it records what the document contains and how it
// is formatted, in units that Word understands, but nothing about pages or
// line breaking.
package model

// Shared sizes, in points, and fonts. The reader needs them to resolve
// relative CSS font sizes and line heights and the writer needs them to build
// the default stylesheet, so they live here.
const (
	BaseSizePt = 11.0 // body text
	CodeSizePt = 10.0 // code blocks and inline code
	BodyFont   = "Calibri"
	MonoFont   = "Courier New" // code blocks and inline code
)

// HeadingSizePt holds the font size of the Heading 1..6 styles.
var HeadingSizePt = [6]float64{20, 16, 14, 12, 11, 11}

// Paragraph spacing of the built-in styles, in twips. The writer builds the
// stylesheet from it, and the reader combines CSS margins with it.
const (
	SpaceAfter        = 160 // Normal and the styles that keep its spacing
	HeadingSpaceAfter = 80
	CaptionSpaceAfter = 200
)

// HeadingSpaceBefore holds the space before the Heading 1..6 styles.
var HeadingSpaceBefore = [6]int{360, 280, 240, 200, 200, 200}

// Spacing is the space a paragraph style leaves before and after its
// paragraphs, in twips. Contextual styles leave none between two paragraphs
// of the same style.
type Spacing struct {
	Before, After int
	Contextual    bool
}

// StyleSpacing returns the spacing of a built-in paragraph style; "" is
// Normal.
func StyleSpacing(style string) Spacing {
	switch style {
	case StyleCaption:
		return Spacing{After: CaptionSpaceAfter}
	case StyleDefinitionTerm, StyleFootnoteText:
		return Spacing{}
	case StyleListParagraph:
		return Spacing{After: SpaceAfter, Contextual: true}
	}
	if n := len(StyleHeadingPrefix); len(style) == n+1 && style[:n] == StyleHeadingPrefix && style[n] >= '1' && style[n] <= '6' {
		return Spacing{Before: HeadingSpaceBefore[style[n]-'1'], After: HeadingSpaceAfter}
	}
	return Spacing{After: SpaceAfter}
}

// Style IDs defined by the built-in stylesheet.
const (
	StyleHeadingPrefix  = "Heading" // followed by 1..6
	StyleQuote          = "Quote"
	StyleSourceCode     = "SourceCode"
	StyleCaption        = "Caption"
	StyleListParagraph  = "ListParagraph"
	StyleDefinitionTerm = "DefinitionTerm"
	StyleVerbatimChar   = "VerbatimChar"
	StyleHyperlink      = "Hyperlink"
	StyleTableGrid      = "TableGrid"
	StyleTablePlain     = "TablePlain"
	StyleFootnoteText   = "FootnoteText"
	StyleFootnoteRef    = "FootnoteReference"
)

// Tri is a three-state flag. Unset means "whatever the paragraph or
// character style says", which lets a heading stay bold without every run
// repeating it, while still allowing an explicit Off.
type Tri int8

const (
	Unset Tri = iota
	On
	Off
)

// Document is a whole converted document.
type Document struct {
	Meta     Meta
	Defaults Defaults
	Blocks   []Block
	Nums     []NumDef
	// StyleNums holds the list of each heading style that has a number.
	StyleNums map[string]NumRef
	// Footnotes are numbered from 1 in the order of their references, which
	// is the order Word numbers them in.
	Footnotes []*Footnote
	// Sections has at least one section. Each but the last ends with the
	// paragraph whose Section it is, and the last ends with the document.
	Sections []*Section
}

// Section is a part of the document on pages of one setup.
type Section struct {
	Page string // the name of its @page rule, or "" for the plain one
	// Headers holds its own headers and footers. A section without one of
	// a kind shows that of the section before it, as in Word.
	Headers []*Header
}

// Header is a header or footer of a section.
type Header struct {
	Footer bool
	Type   string // "default", "first" or "even"
	Blocks []Block
}

// Footnote is the text of a footnote. A FootnoteRef with its ID marks where
// it is referred to.
type Footnote struct {
	ID     int
	Blocks []Block
}

// Defaults is formatting that applies to the whole document, taken from the
// styles of the HTML body. Zero fields mean "use the built-in default".
type Defaults struct {
	Font   string
	Color  string  // RRGGBB
	SizePt float64 // body font size
	Line   int     // line spacing in 240ths of a line
}

// Scale is the ratio of the document's body font size to the built-in one.
// The sizes of the heading and code styles are multiplied by it so they keep
// their proportions.
func (d Defaults) Scale() float64 {
	if d.SizePt <= 0 {
		return 1
	}
	return d.SizePt / BaseSizePt
}

// PageCSS is the page setup a document's CSS @page rules ask for. Lengths
// are in twips.
type PageCSS struct {
	Width, Height int    // the size, 0 when not given
	Orientation   string // "portrait", "landscape" or "" when not given
	Margins       [4]int // by side (Top..Right); -1 when not given
	// Header and Footer are the distances of the header and the footer
	// from the edge of the paper; -1 when not given.
	Header, Footer int
}

// Meta holds document properties.
type Meta struct {
	Title       string
	Author      string
	Subject     string
	Keywords    string
	Description string
	Lang        string
}

// NumFormat names the marker format of a list.
type NumFormat string

const (
	NumBullet      NumFormat = "bullet" // glyph varies with nesting level
	NumDisc        NumFormat = "disc"
	NumCircle      NumFormat = "circle"
	NumSquare      NumFormat = "square"
	NumDecimal     NumFormat = "decimal"
	NumDecimalZero NumFormat = "decimalZero" // 01, 02
	NumLowerLetter NumFormat = "lowerLetter"
	NumUpperLetter NumFormat = "upperLetter"
	NumLowerRoman  NumFormat = "lowerRoman"
	NumUpperRoman  NumFormat = "upperRoman"
	NumNone        NumFormat = "none"
)

// Ordered reports whether the format counts items.
func (f NumFormat) Ordered() bool {
	switch f {
	case NumDecimal, NumDecimalZero, NumLowerLetter, NumUpperLetter, NumLowerRoman, NumUpperRoman:
		return true
	}
	return false
}

// MaxListLevel is the deepest list level Word supports (zero-based).
const MaxListLevel = 8

// NumLevels is the number of levels a list definition has.
const NumLevels = MaxListLevel + 1

// NumLevel is how one level of a list looks.
type NumLevel struct {
	Format NumFormat // "" for a level that is not defined
	Start  int       // the first number
	// Text is the pattern of the marker, where %1 to %9 are the numbers of
	// the levels, or the bullet itself.
	Text string
	// Suffix is what comes between the marker and the text: "" for a tab,
	// "space" or "nothing".
	Suffix string
	// Legal writes the numbers of all levels in decimal.
	Legal bool
	// Left is the indent of the text, First the place of the marker from
	// there (negative for a hanging one) and Tab, if not 0, a tab stop where
	// the first line of text begins.
	Left, First, Tab int
	Props            RunProps // of the marker
	// Style is the heading style that has this number, or "".
	Style string
}

// NumScheme is a list definition, which list instances may share.
type NumScheme struct {
	Levels [NumLevels]NumLevel
	// Multi marks levels made to be used together, as in 1., 1.1 and (a).
	Multi bool
}

// NumDef is one list instance. Each HTML list gets its own so that numbering
// restarts; bullet lists that look the same may share one.
type NumDef struct {
	ID     int // w:numId, starting at 1
	Scheme *NumScheme
	// Starts holds the numbers that levels start from when the instance is
	// first used, or -1 for a level that goes on.
	Starts [NumLevels]int
}

// NumRef attaches a paragraph to a list.
type NumRef struct {
	ID    int // 0 for a heading without the number that its style has
	Level int
	// Label is the number as text, where it is known.
	Label string
	// Style says that the paragraph's style has the same number already.
	Style bool
	// Indented says that the paragraph's indents replace those of the level,
	// also where they are 0.
	Indented bool
}

// Block is a block-level node: *Paragraph, *Table, *HorizontalRule or *TOC.
type Block interface{ block() }

// Paragraph is a paragraph of inline content.
type Paragraph struct {
	Props   ParaProps
	Inlines []Inline
}

// ParaProps is paragraph formatting. Lengths are in twips.
type ParaProps struct {
	Style       string // style ID; empty means Normal
	Align       string // "", "left", "center", "right" or "both"
	IndentLeft  int
	IndentRight int
	FirstLine   int // negative values are a hanging indent
	Line        int // line spacing in 240ths of a line; 0 means unset
	// SpaceBefore and SpaceAfter replace the style's spacing, in twips,
	// where the Set flags say so.
	SpaceBefore, SpaceAfter       int
	SpaceBeforeSet, SpaceAfterSet bool
	// NotContextual turns off the style's contextual spacing, so that the
	// spacing set here shows next to a paragraph of the same style.
	NotContextual bool
	Shade         string
	// Borders are the edges of the box the paragraph is in, or nil. Word
	// draws adjacent paragraphs with identical borders and indents as one
	// box, so every paragraph of a box shares the same values.
	Borders         *[4]Border
	Tabs            []TabStop // custom tab stops, in increasing position
	KeepNext        bool
	KeepLines       bool
	PageBreakBefore bool
	Bidi            bool
	Num             *NumRef
	// MarkFont and MarkHalfPt are the font and size of the paragraph mark,
	// which give an empty paragraph its height, or unset for the style's.
	MarkFont   string
	MarkHalfPt int
	// Spacer marks an empty paragraph one point high that keeps two shaded
	// blocks apart; only Shade applies to it.
	Spacer bool
	// Section, if set, ends with this paragraph.
	Section *Section
}

// TabStop is a custom tab stop. Pos is in twips from the start of the text
// area; Align is "left", "center" or "right".
type TabStop struct {
	Pos   int
	Align string
}

// HorizontalRule is a thematic break.
type HorizontalRule struct {
	IndentLeft int
}

// Border is one edge of a table, cell or paragraph box.
type Border struct {
	Style string // "", "single", "dashed", "dotted", "double" or BorderNil; "" means none
	Size  int    // eighths of a point
	Color string // RRGGBB, or "" for automatic
	Space int    // points between the border and the text (paragraphs only), 0..31
}

// BorderNil removes a border that a table style would draw.
const BorderNil = "nil"

// Sides indexes the edges of a box.
const (
	Top = iota
	Left
	Bottom
	Right
)

// Table is a table whose rows have been normalised: in every row the column
// spans add up to len(Cols).
type Table struct {
	Style   string // StyleTableGrid or StyleTablePlain
	Cols    []int  // column widths in twips
	Rows    []Row
	Indent  int
	Align   string     // "", "center" or "right"
	Width   int        // twips; 0 means automatic
	Borders *[4]Border // outer borders set by CSS, or nil
	// Fixed keeps the column widths as given instead of letting the reader
	// fit them to the content.
	Fixed bool
	// CellMargins are the default margins of the table's cells, in twips,
	// by side; -1 means the table style's. nil means the style's on every
	// side.
	CellMargins *[4]int
	// BidiVisual lays the columns out from right to left, the first on the
	// right. Indent is then from the right. Borders and margins, of the
	// table and its cells, stay by their side on the page.
	BidiVisual bool
}

// NoMargins is a set of cell margins that are all the table style's.
var NoMargins = [4]int{-1, -1, -1, -1}

// Row is a table row.
type Row struct {
	Cells     []Cell
	Header    bool
	CantSplit bool
	Height    int // twips, at least; 0 means automatic
}

// VMerge states for vertically merged cells.
const (
	VMergeNone = iota
	VMergeRestart
	VMergeContinue
)

// Cell is a table cell.
type Cell struct {
	Blocks  []Block
	ColSpan int
	VMerge  int
	Width   int    // twips; 0 means automatic
	Shade   string // RRGGBB or ""
	VAlign  string // "", "top", "center" or "bottom"
	Borders *[4]Border
	// Margins are the space between the borders and the content, in twips,
	// by side; -1 for the table's. nil means the table's on every side.
	Margins *[4]int
}

func (*Paragraph) block()      {}
func (*Table) block()          {}
func (*HorizontalRule) block() {}
func (*TOC) block()            {}

// TOC is a table of contents: a field that Word can update, listing the
// headings of levels 1 to Levels. Its cached result is filled from the
// headings by the writer.
type TOC struct {
	Levels int // 1..9
}

// Inline is an inline node: *Text, *LineBreak, *Link, *Image, *Bookmark,
// *FootnoteRef or *Field.
type Inline interface{ inline() }

// Text is a run of text with uniform formatting. A newline in Text is a line
// break and a tab is a tab stop.
type Text struct {
	Text  string
	Props RunProps
}

// LineBreak is a forced line break.
type LineBreak struct{}

// Link is a hyperlink. Exactly one of URL and Anchor is set.
type Link struct {
	URL     string
	Anchor  string // bookmark name
	Tooltip string
	Inlines []Inline
}

// Image is an inline picture. Width and Height are in EMUs. SVG, when set,
// is the drawing that Data is a rendering of; readers that understand SVG
// show it instead.
type Image struct {
	Data   *ImageData
	SVG    *ImageData
	Width  int64
	Height int64
	Alt    string
}

// ImageData is the encoded image. One ImageData may be shared by several
// Image nodes.
type ImageData struct {
	Bytes       []byte
	Ext         string // "png", "jpeg", "gif" or "svg"
	ContentType string
}

// Bookmark is a named location that internal links can point at.
type Bookmark struct {
	Name string
	// Open says that a BookmarkEnd of the same name follows in the paragraph.
	// Otherwise the bookmark is empty.
	Open bool
}

// BookmarkEnd is the place after the text of a bookmark.
type BookmarkEnd struct {
	Name string
}

func (*Text) inline()        {}
func (*LineBreak) inline()   {}
func (*Link) inline()        {}
func (*Image) inline()       {}
func (*Bookmark) inline()    {}
func (*BookmarkEnd) inline() {}
func (*FootnoteRef) inline() {}
func (*Field) inline()       {}

// Field is a field that Word fills in, such as PAGE, with Text as the
// result shown until it does.
type Field struct {
	Code  string
	Text  string
	Props RunProps
}

// FootnoteRef is the reference mark of a footnote, numbered by the reader.
type FootnoteRef struct {
	ID int
}

// Vertical alignment of a run.
const (
	VertNone int8 = iota
	VertSuper
	VertSub
)

// RunProps is character formatting. It is comparable so that adjacent runs
// with equal formatting can be merged.
type RunProps struct {
	Style      string // character style ID
	Font       string
	SizeHalfPt int
	Bold       Tri
	Italic     Tri
	Underline  Tri
	// UnderlineStyle is "" for a plain line, or "double", "dotted", "dash" or
	// "wave", and UnderlineColor its RRGGBB, or "" for that of the text.
	UnderlineStyle string
	UnderlineColor string
	Strike         Tri
	DoubleStrike   bool // the line of Strike is double
	SmallCaps      Tri
	Caps           Tri
	Color          string // RRGGBB; "auto" for Word's automatic colour, over a character style's; "" for unset
	Shade          string // RRGGBB
	Vert           int8
	RTL            bool
	Lang           string
	Spacing        int // letter spacing in twentieths of a point
}
