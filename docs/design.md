# Design notes

This file records how htmltodocx is built and why. It doubles as the record that the work is independent: every decision here was made from the public specifications and from looking at how documents behave, not from another converter's source.

## Clean-room rules

1. **Sources are the specifications:** ECMA-376 (Office Open XML), the WHATWG HTML Standard, the CSS specifications.
2. **Nothing other tools write is committed.** Files produced by other converters or word processors live only in the git-ignored `oracle/` folder.
3. **Test inputs are our own.** Everything in `testdata/` was written for this project. Golden files are produced by this library.
4. **Dependencies must be permissively licensed.** Today that is only `golang.org/x/net`, `golang.org/x/text`, `golang.org/x/image` and, through it on amd64, `golang.org/x/sys/cpu` (all BSD-3-Clause, from the Go project).
5. **The default stylesheet is ours.** `internal/ooxml/package.go` builds `styles.xml` and `numbering.xml` from the specification. Style *names* such as "heading 1" and "Table Grid" are Word's standard built-in names, used so that Word's navigation pane, style gallery and table of contents recognise them. Their definitions are our own.

## Pipeline

```
HTML bytes
  │ charset detection, golang.org/x/net/html (HTML5 parsing)
  ▼
DOM
  │ internal/dom: block/inline separation, white-space collapsing,
  │ style cascade (internal/css), list numbering, table grid
  ▼
internal/model: Blocks and Inlines with resolved formatting, in Word units
  │
  ▼
internal/ooxml: document.xml, styles.xml, numbering.xml, rels, media
  ▼
zip → .docx
```

The model is the seam. The reader knows nothing about XML and the writer knows nothing about HTML or CSS, so each can be tested and replaced alone. Reference documents only touch the writer; a future Markdown reader would only produce the model.

## Decisions

### Public API

- `Convert(ctx, io.Reader, io.Writer, *Options)` streams in and out. `nil` options mean defaults, and every zero value is a sensible default (A4, one inch margins, all CSS).
- **No I/O unless asked.** HTML is often untrusted. An `<img src>` or `<link href>` must not be able to make the library read a file or call a server. All such access goes through `Options.Resources`, which the caller supplies. `DirLoader` is the safe ready-made choice for files on disk; it uses `os.Root`, so paths cannot escape the directory even through symlinks.
- **Errors are for I/O, not for content.** Anything the converter cannot represent degrades to text and is reported through `Options.Warn`. The exceptions are the HTML parser's limit of 512 nested elements, and a reference document that cannot be used (`ErrReference`).

### Formatting model

- **Three-state toggles.** Bold, italic and friends are `Unset`, `On` or `Off`. `Unset` means "as the Word style says". A heading's runs are therefore not marked bold (the Heading style is), yet `font-weight: normal` inside a heading can still switch bold off explicitly. "Off" is only written where something would otherwise turn the property on.
- **Body styles become document defaults.** `body { font-family; color; font-size; line-height }` is extremely common. Writing it on every run would bloat the file and make it painful to restyle, so it is hoisted into `docDefaults`. Heading and code sizes scale with the body size to keep their proportions.
- **Keeping blocks together.** `break-inside: avoid` gives every paragraph of the element `w:keepLines`, and a table row `w:cantSplit`. `break-after: avoid` gives the element's last paragraph `w:keepNext`. Word cannot forbid a break before a paragraph, so `break-before: avoid` gives `w:keepNext` to the paragraph before it instead. The legacy `page-break-` forms work the same way.
- **Letter spacing** is resolved to points once the element's own font size is known, so `em` refers to the element that declares it, whatever the order of its declarations, and children inherit the length, as in CSS. It is written as `w:spacing` on every run, limited to Word's 1584pt either way.
- **Line height is divided by the font's own.** CSS multiplies the font size, and Word's multiple (`w:lineRule="auto"`) multiplies the font's line height, which is larger: 1.22 times the size for Calibri. Written as the same number, lines came out about a fifth further apart than in a browser. A `line-height` is turned into a multiple of the font size, as before, then divided by the line height of the paragraph's font (or, on `body`, the default font) from a small table (`fontLineHeights` in `internal/dom/measure.go`). Fonts not in it use the average of those that are, 1.17. The table holds the height Word gives a line of single spacing: the larger of `usWinAscent + usWinDescent` and the `hhea` ascender, descender and line gap, over the units per em, read from the font files (Carlito and Caladea for Calibri and Cambria, which match them). `line-height: normal` is single spacing, since both use the font's height. The value stays a multiple and is not written as an exact height, which would cut off tall characters and pictures. Lengths are converted the same way, so they come out right for the font of the element that declares them. A document without `line-height` keeps the default spacing (`264`, 1.1 lines).
- **Right to left.** Word's left and right indents, and its left and right borders of table cells and tables, are the start and end of right-to-left text: ECMA-376 names them `start` and `end` in the strict schema. Its paragraph borders keep their physical sides. So CSS `margin-left` and `margin-right` are mapped to the start or end of the element's text by its direction when they are read, logical properties (`margin-inline-start`, `border-inline-end`, `padding-inline`) to the physical sides, and the indent that makes room for a box's left border goes on the end side of a right-to-left paragraph. A table whose direction is right to left, set on it or inherited, gets `w:bidiVisual`, which puts its first column on the right as a browser does. The model keeps the borders and margins of its cells by their side on the page, and the writer mirrors the borders, and a right alignment, for Word. Cell margins (`tcMar`, `tblCellMar`) are not mirrored: Word 16 keeps them on their side of the page in such a table.
- **Margins.** Only margins from the author's CSS are followed, and between two paragraphs each margin is written as it is, since Word leaves the larger of the two spaces, as a browser does. The decisions and the reasons for them are in [`margins.md`](margins.md).
- **Font sizes.** Absolute units are converted exactly (1px = 0.75pt). `em` and `%` are relative to the parent. With no CSS, text is 11pt. `rem` and the size keywords scale from the root size, which is 11pt unless `html` sets one.
- **Page background and page margins are ignored.** `background` and `margin` on `html` and `body` describe the browser page, not paragraphs.
- **White backgrounds are dropped** when nothing behind them is coloured. Many pages set `background: white` on wrappers; shading every paragraph white would be noise.
- **Backgrounds are single colours.** Word shading cannot draw images or gradients. A gradient becomes the average of its stops (weighted by alpha, so transparent stops thin it rather than darken it), which is closest to the tone a reader sees; a gradient layer wins over a background colour in the same declaration because it is painted on top. Each element carries the colour drawn behind it (its backdrop), and translucent backgrounds and text colours are blended over that, not over white: a white 12% pill on a navy header is dark, not near-white.
- **Unreadable text gets the automatic colour.** If a run's colour has a WCAG contrast ratio below 1.3 against the backdrop actually drawn, the colour is dropped with a warning, and Word's automatic colour (black, or white on dark shading) is used. The threshold is low on purpose, so faint but visible text is left alone. The same check applies to a body colour moved into the document defaults, since the page background is never drawn. Before this, model-written pages with gradient banners or dark page backgrounds produced white text on a white page.

### White space and blocks

The reader follows the CSS model: runs of collapsible white space become one space, including across inline element boundaries; space at the start and end of a block disappears; a `<br>` at the end of a block adds no line unless it is the block's only content. Inline content that is a direct child of a block container forms an implicit paragraph. A block element inside an inline one splits the paragraph, and the inline formatting continues on both sides.

Paragraphs are collected as a flat list of items and trimmed when the block ends. Text is appended to a byte slice, not concatenated, so thousands of small text nodes stay linear.

### Boxes: borders and padding

A block with a border, or with a background and padding, is a box (`boxBlock` in `internal/dom/convert.go`). Its content is converted first, as if inside a table cell, and then drawn one of two ways:

- **One paragraph keeps paragraph borders** (`w:pBdr`): a heading's underline, a one-line callout, a pill, a card footer with a rule above it. Every reader draws the borders of a single paragraph whole. The paragraph is moved from the cell's frame to the page's: its indents grow by each border's width plus its spacing (Word draws a paragraph border outside the indent), and its tab stops move with it.
- **Anything more becomes a one-cell table.** CSS borders become cell borders, the background becomes cell shading and the padding becomes cell margins (`w:tcMar`). The table takes the width left at that point, or the box's own `width`, centred by auto margins; its layout is fixed. Lists, tables and nested boxes stay inside the box, and the row may break across pages.

Why not paragraph borders throughout: Word joins adjacent paragraphs with identical borders and indents into one box, but other readers do not. Word for the web draws the sides of each paragraph only beside its own text, so a card of a heading and a paragraph broke into fragments, and any part of a box with different indents or borders (a list, a ruled footer) was drawn outside it. Every reader draws a table cell as one box. A single paragraph stays a paragraph because a table for every underlined heading would be worse to edit.

- **A rule above or below a section is not a box.** A block whose only decoration is a top or bottom border, with no background, such as `.report-section { border-bottom: 1px solid; padding-bottom: 28px }`, is converted as usual, and the rule goes on its first or last paragraph (`ruledBlock`). Where the section starts or ends with a table, an empty paragraph between the table and the rule carries it, standing in for the padding, so the rule does not merge with the table's border. As a table, a section separator turned the whole section into one cell, and Word for the web drew the cell's border again wherever the row broke across a page.
- **List items without markers** that are boxes or flex and grid containers, such as a list of cards with `list-style: none`, are laid out like any block. A list item with a marker keeps paragraph borders, since a table cannot carry its number, but its flex layout is still applied.
- **Padding** becomes the border's distance from the text (`w:space`, at most 31pt) for a paragraph, and the cell margin for a table. On a shaded side without a border, a paragraph gets a hairline border in the background colour, since shading fills a paragraph only up to its borders; a cell is shaded to its edges anyway. With no background, padding on a side without a border draws nothing, so wrappers such as `.container { padding: 20px }` are not boxes.
- **Nesting** is capped at five tables, counting real tables (`maxBoxTables`). Deeper boxes, boxes too narrow for an inch of text, and a box that would carry a list item's marker use paragraph borders inside the innermost table, indented as above, with at least an inch left for the text.
- **Sibling boxes are kept apart.** Two adjacent one-paragraph boxes with equal borders would merge into one in Word, as would list items that each have a rule under them. When a bordered paragraph follows one with equal borders, the lowest bit of its border colours is flipped: invisible, but enough to make the borders differ. Tables need no such care: the writer puts a paragraph between adjacent tables, which Word would otherwise join.
- **Shaded blocks with space between them are kept apart.** A block with only a background is not a box: its paragraphs are shaded. Word shades the space after a paragraph whenever the next paragraph is shaded, in any colour, so two cards in a grid with `gap: 10px`, or two shaded `<p>` elements with their default margins, were drawn as one block. Where a browser leaves space between a shaded paragraph and the next block that starts shading of its own (a margin set by CSS, the default margin of tags such as `p`, headings, lists and `blockquote`, or a flex or grid gap), an empty paragraph one point high, without the block's shading, goes between them (`keepShadingApart`). Word then leaves the first paragraph's space after unshaded, and the gap shows at the usual paragraph spacing, not at the CSS size. Blocks with nothing between them still touch, as in a browser. Inside a shaded container the spacer takes the container's colour, but the space above it keeps the first block's colour, so there the gap is one point.
- **A page break before a box** that becomes a table is written on an empty paragraph before it, since Word ignores page breaks inside tables.
- **The paragraph ending a cell.** A cell must end with a paragraph. After a nested table that paragraph is set to one point high, so a box ending with a table has no blank line at its foot.
- **Rounded corners and shadows are dropped silently.** They are decoration that neither paragraphs nor cells can draw.
- **Not attempted:** borders on `html`, `body` and inline elements; percentage padding; list items with a marker becoming tables.

### Badges

Models draw icons as small fixed-size flex boxes with a background: a 28px square holding "↗" beside a KPI label. As blocks they became a shaded band across the page with the icon on its own line. A block-level element with a fixed width of at most 48px and at most four characters of text, with no blocks or pictures inside, is laid out inline instead (`isBadge` in `internal/dom/layout.go`). Its background becomes character shading, with a no-break space on each side for the room around the icon. In a spread flex row it takes its place in the tab-stop layout like any inline item.

In a flex row, a short inline item (a badge, a step number) followed by a block of text is put at the start of that block's first paragraph, as a browser shows it beside the text. If the block starts with a table or a rule, or makes no paragraph, the item keeps a line of its own.

### Generated content

`::before` and `::after` (and the older one-colon forms) are supported because models use them for text the reader sees: checkbox and arrow bullets, "Note:" labels, and clause numbers built from counters (those become real numbering, see "Numbers from CSS counters"). The engine keeps rules for each pseudo-element in their own index (`internal/css/css.go`), so an ordinary element never tests them. A pseudo-element inherits from its element, gets its own declarations through the same cascade, and its text is added at the start or end of the element's content with its own run formatting (`internal/dom/generated.go`).

- **Content:** strings with CSS escapes, `counter()`, `counters()`, `attr()`, `open-quote` and `close-quote`. `url()` images are skipped with a warning. Empty content draws nothing, which covers the many decorative bars and dots built from `content: ""` with a background or border.
- **Counters** follow CSS scoping: a reset applies to the element, its following siblings and their descendants; a reset on a sibling replaces the sibling's counter; using a counter that is not in scope creates one. Reset, increment and set run in that order. Elements that are not displayed do not count. Counter styles are decimal, decimal-leading-zero, the latin, alpha and roman styles, disc, circle, square and none.
- **Display:** a `display: block` pseudo-element is its own paragraph; any other is inline. One that is absolutely positioned (a marker placed in the padding) is kept a space apart from the text, since in a browser it does not touch it.
- **Not supported:** pseudo-elements on lists and table cells, the built-in `list-item` counter, and `::marker`, `::first-line` and `::first-letter`.
- **Bounds:** generated text is limited to 4 MB per conversion, since `counters()` on a deeply nested counter read by many elements is quadratic. Counter lookups only check the innermost instance, because instances are pushed in document order and each scope lies inside the one below it.

### SVG

Inline `<svg>` and SVG files in `<img>` become pictures with two parts: the drawing itself, attached through the `svgBlip` extension that Word 2016 introduced, and a PNG rendering that the picture names as its image. Word shows the SVG, sharp at any size; readers that do not know the extension show the PNG. This is the only way DOCX carries SVG, and how Word itself saves it. The code is in `internal/svg`, and `internal/dom/svg.go` connects it.

- **The embedded copy is rebuilt, not passed through** (`internal/svg/encode.go`). SVG is a document format with scripts, event handlers, external images and stylesheets. The copy keeps an allowlist of drawing elements and presentation attributes, links only to ids inside the drawing (`url(#id)`, `href="#id"`), and folds CSS that the page applied to the drawing into attributes. `<a>` becomes `<g>`. Attributes are written in name order so output stays reproducible.
- **The PNG is drawn by a small renderer** on `golang.org/x/image/vector`: paths (all commands, arcs included), basic shapes, `<use>` and `<symbol>`, transforms, viewBox and `preserveAspectRatio`, fill and stroke colours, opacity and `currentColor`. Fills use the nonzero rule. Strokes are built as quads and round joins wound the same way, so a translucent stroke is painted once where pieces overlap. Gradients become the average of their stops, as backgrounds do. Not drawn: text (it needs fonts), clip paths, masks, filters, patterns, markers and dashes. The PNG is twice the CSS size, at most 1024 pixels a side.
- **Size** comes from CSS, then the `width` and `height` attributes, then the viewBox, then the browser default of 300×150. `currentColor` is the text colour around an inline drawing; an SVG file in `<img>` does not inherit it, as in a browser.
- **Alt text** is the drawing's `<title>` or `aria-label`; `aria-hidden="true"` makes it decorative. Drawings with nothing to draw, such as sprite sheets of `<symbol>`s with zero size, are skipped silently.
- **Bounds:** 20,000 nodes and 128 levels per drawing, 200,000 points after flattening, 50,000 elements drawn counting `<use>` again, `<use>` nested 8 deep, 64 megapixels of fill work per drawing, and 32 megapixels of PNG per conversion. Past the last, drawings get a one-pixel PNG with a warning; Word still shows the SVG.

### Flex and grid

Word has no side-by-side layout for paragraphs, but flex and grid items must at least stay apart: in a browser each item is its own box, so `<span>Core</span><span>Go</span>` in a grid reads as two cells, while the plain white-space rules would glue it into "CoreGo". The converter follows CSS in treating every item as a separate box (text runs that are only white space are not items, empty items are skipped) and approximates the arrangement in `internal/dom/layout.go`:

- If any item is block-level, or the flex direction is a column, or a grid has one column (the CSS default) or a width-dependent column count (`auto-fill`, `auto-fit`), every item becomes its own block. CSS "blockifies" flex and grid items, so this is the faithful reading when there is no horizontal layout.
- A flex row of inline items stays one paragraph. With `justify-content: space-between`, `space-around` or `space-evenly`, items are separated by tabs; the last stop is right-aligned at the right edge and any in between are centred, which reproduces the common "title … date" line. A space is written before each tab: when the text before a stop already reaches past it, Word and Google Docs give the tab no width and the items would touch. When there is room the space is invisible. Otherwise items are separated by a space, standing in for `gap`, and `justify-content: center` or `flex-end` aligns the paragraph.
- A grid of inline items becomes one paragraph per grid row, items separated by tabs, with left tab stops where the columns start. Column widths come from `grid-template-columns` (lengths, percentages, `fr`, `minmax()` by its maximum, `repeat()` with a fixed count) and the column gap. At most 32 columns are taken from `repeat()`.
- `inline-block`, `inline-flex` and `inline-grid` boxes stay inline, with a space inserted when a letter or digit would otherwise touch them, so badges and pills do not run into the next word ("1 Summary", not "1Summary").

Tab stops are positions from the start of the text area, so they are computed from the paragraph indent and the width available in the current context (page or table cell).

### Lists

Each HTML list becomes its own `w:num`, pointing at an abstract definition shared by every list of the same format. A separate `w:num` with a start override is how Word restarts numbering, so two `<ol>` elements never run on from each other, and `start` works. Bullet lists of one format share a single `w:num`.

The first paragraph of an `<li>` carries the number. Further blocks in the same item (paragraphs, code, tables) are indented to the item's text but not numbered. An item with no text of its own, such as one that starts with a nested list, still gets its marker, as in a browser. An item without a marker (`list-style: none`) is a plain paragraph with the indent of its level, and the list goes on counting after it.

- **Indents** (`internal/dom/lists.go`). Where CSS sets the padding or the margin at the start of a list or its items, the text is indented by their sum over the levels, and the list gets a definition with that indent. Without such CSS a level is 36pt. The marker is 18pt before the text, or less where the indent has no room for it. A list with markers whose indent adds up to 0, as after `* { padding: 0 }`, keeps the 36pt: a browser draws its markers outside the page.
- **Carrying on.** HTML has no way to say that a list goes on from the one before it. `data-continue` on an `ol`, which `docxtohtml` writes, makes it the same list in Word, so adding an item to the first one numbers the second anew. It works at each level and for numbers from counters.
- **`@counter-style`** with `system: extends` gives the marker its prefix and suffix, such as `(a)`. Other systems are reported.

### Numbers from CSS counters

Contracts and standards number their clauses with counters: 4.2, (a), Article IV. A `::before` becomes Word numbering (`internal/dom/numbers.go`) when it belongs to a list item, a heading or a paragraph, holds only strings and counters, and its last counter goes up by one with that element. All others stay text.

1. **While converting,** the number is kept as a mark on its paragraph: for each counter its instance, its kind of number and its value, and the text between them.
2. **At the end,** counters are put together into families. Two belong together when one number shows both, or when the items of one are inside those of the other. A family becomes one multi-level definition (`w:abstractNum`). A counter is a level below those that are shown before it or that count the items around it.
3. **Word's counting is followed** through the paragraphs of a family and compared with the values CSS gave. Where they differ, the list starts again at the right number (a new `w:num` with `w:startOverride`). Where that is not possible, the number of that paragraph is text: a second look for the same counter, a number above that has no item of its own and is not at the start (`1.0.1`), a `%`, or more than the 31 characters Word allows. So a number is never wrong, only sometimes not alive.

- **The start of a level above the first item,** as in a document that begins with 4.1, is written into the definition (`w:start`). LibreOffice ignores `w:startOverride` for a level that has no paragraph, and so a list that begins below its first level has a definition of its own.
- **Lists share a definition** when their levels look the same and they follow each other. Word counts for the definition, not for the list, so lists that are mixed need one each.
- **`w:isLgl`** is set where a decimal number shows a level above that is written in another way, as in Article II with 2.1 below it.
- **Place.** A positioned `::before` is a number beside the text: the hanging indent, or a tab stop where the first line has an indent, comes from where CSS puts it. Any other is a number in the line, followed by a space (`w:suff`).
- **Headings** whose style has the number on most of its paragraphs are numbered by the style (`w:pStyle` and `w:numPr` in the style), so a new heading in Word gets the next number. The others say that they have none. With a reference document the styles are its own, and each heading is numbered by itself.
- **The table of contents** shows the numbers in its cached entries.
- `start` on a list whose items have a counter sets that counter, though a browser does not do so: the author says what is meant.
- Numbers in footnotes stay text. After `z`, Word writes `aa, bb, cc` where CSS writes `aa, ab, ac`.

The tests count the numbers from the written files by the rules of the standard. Random documents were also compared with LibreOffice on 2026-12-17: 3,701 numbers in 150 documents, all the same.

### Tables

Tables are laid out in two passes. The first places every cell on a grid, resolving `colspan` and `rowspan` the way the HTML table model does; the second converts cell contents once column widths are known (images need the width to fit). Word needs every row to cover every grid column, so cells hidden by a rowspan are written as `w:vMerge` continuation cells and short rows are padded with empty cells. A colspan that would run into a rowspan from above is cut short. Tables wider than Word's 63 columns are truncated with a warning.

Borders:

- If CSS puts a border on the table or any cell, borders are written exactly as CSS says, per side.
- **The table's frame wins on its own edges.** In Word a cell's border replaces the table's border on the same edge, so `.lined { border: 2px solid } .lined td { border-bottom: 1px solid #ccc }` lost the bottom of the frame: the last row's grey rule was drawn instead. CSS draws both when borders are separate and keeps the wider when they collapse, so a cell on an edge takes the table's border there unless its own is wider (`keepOuterBorders` in `internal/dom/table.go`). A side the cell leaves empty already shows the table's border.
- `border="0"`, or CSS that removes the table's border or the borders of every cell (`td { border: none }`, `border: 0`, `border-width: 0`), gives a borderless table. Tables without borders are the usual way to put things side by side, such as signature blocks.
- In a table with the grid, a cell side whose border CSS removes is written as `w:val="nil"`. Its neighbour still draws a shared edge, as it would in a browser with either border model, so this mostly shows on the table's outer edges.
- Otherwise the table gets a thin grid. A browser would draw an unstyled table with no borders at all, but an invisible grid is rarely what someone wants in a Word document. This is a deliberate departure.

Space after: paragraphs are spaced by the 8pt after each one, and Word puts no space after a table, so the text below a table (or a box drawn as one) touched its bottom border. The writer gives a paragraph that follows a table the same 8pt before it, unless a CSS margin says otherwise (see `margins.md`). Headings keep the larger space their style gives them, and empty paragraphs, such as one carrying a section's rule, are left alone because they are a line of space already. A list item after a table nested in the previous item also gets the space, where a browser would leave none; telling the two apart would need the writer to know about HTML.

Width: tables shrink to fit their content, as in a browser, unless a width is given. Column widths follow the browser's automatic table layout (`columnWidths` in `internal/dom/table.go`). Widths given on `col`, `th` and `td` are kept. Each other column gets at least its minimum, the width of its longest word, and the room left over is shared in proportion to how much more each would take to fit its text on one line. Before this, columns were equal, and a narrow first column of names broke words in the middle ("Organi / c Search").

Height: a row is at least as high as the height on the row or the largest height on its cells (CSS or the `height` attribute), written as `w:trHeight` with `w:hRule="atLeast"`, since a row in a browser grows with its content. A cell that spans rows is left out, since its height is shared among them, and so are percentages.

Text is measured without fonts (`internal/dom/measure.go`): each character has an estimated width by class (narrow, digit, lower case, capital, wide CJK), scaled by the font size of the element holding the text, with more for bold, upper case and `letter-spacing`. Estimates get 15% of slack, because the reader may substitute a wider font. When the minimums do not fit, room is found in steps before any word breaks: cell margins narrow from 0.075 to 0.04 inch, then the slack shrinks as far as needed. If even bare minimums do not fit, the normal margins are kept and the columns with the longest words give way first, so short words stay whole. A picture with a definite width is measured at its CSS width, including a width given by an HTML attribute. A percentage depends on the column being measured, so a picture with a percentage or no width, like a nested table, is given room as if it held a long line.

### Links and bookmarks

`#fragment` links become internal Word links only when the target id exists; otherwise the text is kept and the link dropped. Bookmarks are written for headings and for ids that something links to, not for every id, since real pages carry hundreds. Ids are mapped to names Word accepts (letters, digits, underscore; 40 characters; unique ignoring case).

### CSS engine

`internal/css` is a small engine written for this job: a tolerant stylesheet parser, selectors with specificity, and a matcher over the parser's nodes. Rules are indexed by the id, class or tag of their last compound selector, so an element only tests rules that could match it. Matching one selector against one element has a fixed work budget, which stops stylesheets built from long chains of descendant combinators from taking exponential time.

CSS variables follow the Custom Properties specification. `--name` declarations take part in the cascade like any property (specificity, `!important`) and inherit. Each element that defines variables gets an immutable scope pointing at its nearest defining ancestor; values are resolved when the scope is built, so a descendant inherits the resolved value rather than re-resolving the reference in its own context. Variables in a cycle are invalid, and an invalid variable still hides the one it would inherit. Other declarations have `var()` substituted just before they are applied.

One deliberate departure: a declaration whose `var()` cannot be resolved should make the property `unset`. The converter does not implement `inherit`, `initial` or `unset` yet, except for a link's `color` (below), so such a declaration is dropped and the previous winner stays.

**Link colour keywords.** A link's colour and underline are left to Word's Hyperlink character style, so that links look like links in Word and stay editable as such. `a.plain { color: inherit; text-decoration: none }`, common for links that should read as text, therefore stayed blue. On a link, `color: inherit`, `unset` and `currentcolor` now write the surrounding colour on the run: the parent's, else the document default moved there from `<body>`, else Word's automatic colour (`auto`). `initial` writes `auto`; `revert` keeps the Hyperlink style's colour, which is what a browser's link colour stands for. Variables matter here because of what models write: a print rule such as `th { background:#fff !important; color:var(--primary) !important }`, with variables dropped, left the screen rule's white text on a white cell.

Substitution is bounded for hostile input: one substituted value may not exceed 8 KB (`css.MaxVarLength`), fallbacks nest at most 32 deep, and one conversion produces at most 32 MB of substituted text before further `var()` references are ignored with a warning. Variables are resolved in name order so output stays reproducible.

The document is treated as print media: `@media print` and `@media all` apply; screen-only blocks and anything with a feature query (`min-width` and so on) do not, because those are written for viewport sizes that mean nothing on paper.

### Cell padding

`padding` on `td` and `th`, and the `cellpadding` attribute on `table`, become cell margins. CSS wins over the attribute, so `cellpadding="8"` with `td { padding: 0 }` gives no padding; `box.padSet` records which sides CSS set, because `padding: 0` must still win. When every cell has the same padding it is written once, as the table's `w:tblCellMar`, which keeps files small and is how a Word author would set it; otherwise each cell gets its own `w:tcMar`. A side nobody set is left out and keeps the table style's margin. Percentages are ignored, since they would refer to the containing block's width. Margins are capped at an inch, and `cellpadding` at 96px.

Column widths are measured with each column's own padding (the widest its single-column cells ask for), so padding widens a column rather than squeezing its text. The narrower margins used when a table does not fit only replace the style's defaults, never padding the author set.

### Page setup

The page comes from three places, in order of strength: `Options.Page`, a reference document (below), and the document's CSS `@page` rules, then the defaults (A4 portrait, one inch). Each field counts on its own: a caller who sets only `Landscape` still gets the `@page` size, turned. The CLI passes its page flags only when they are given, so a document's own `@page` is not overridden by the flags' defaults.

`@page` is read only when all CSS is applied. `size` takes `auto`, `portrait`, `landscape`, a named size (A3 to A5, B4, B5, JIS-B4, JIS-B5, letter, legal, ledger) with or without an orientation, or one or two lengths; `margin` and its longhands take one to four lengths. Only absolute units count, since a page has no font size or containing block for `em` or `%` to refer to. `--header-distance` and `--footer-distance` set how far the header and footer are from the edge of the paper (half an inch by default). Rules that select some pages (`:first`, `:left`, `:right`) are ignored with a warning, and so are margin boxes such as `@top-center` (issue #51). Later rules win. Sizes are clamped to Word's limits (1 to 22 inches); margins that leave less than an inch of text are dropped, as before.

The page has to be known before the body is converted, because image and table widths depend on the text width. `dom.Options.Page` is a callback: the reader calls it once the stylesheets are read, and the caller settles the page and returns the text area.

### Sections

- **A named page starts a Word section.** Where the `page` property of an element changes the page that the content is on, the reader starts a section, as a browser starts a page there. `dom.Options.NamedPage` settles the setup of each named page once: what its `@page` rules give, over the setup of the plain pages, including `Options.Page` and a reference document. A name without rules has the setup of the plain pages, and still starts a section. While a named page lasts, widths of tables and images, and the header, use its text area.
- **Word starts a section only between blocks of the body,** so a change inside a table, a list, a box or a note is ignored with a warning.
- **A section ends with its last paragraph,** which holds its properties (`w:sectPr` in `w:pPr`). After a table, a paragraph one point high is added for them. The last section's properties end the body.

### Headers and footers

- **Hidden `header` and `footer` elements are the headers and footers,** in the form `docxtohtml` writes. Those at the start of the body are the document's; those in the element that starts a named page are that section's. Hidden ones elsewhere are dropped, as before, and those that are not hidden are text. `data-page="first"` and `"even"` give the first and even pages theirs, and a later one of the same kind replaces an earlier one. They are converted like the body, into parts of their own (`header1.xml` and so on) with their own relationships, and a footnote reference in them is text.
- **What the pages show is what a browser would show,** where Word's rules differ. In Word a section shows its default header on its first page and on even pages unless it has one for them, but only while these pages are not set apart (`w:titlePg` on the section, `w:evenAndOddHeaders` for the whole document). Where they are, a section with a default header and none for these pages gets the default one there too. In Word a section without a header of its own shows that of the section before, as wide as it was made; in the HTML it shows the document's, as wide as the text of its own pages. So a section after one with its own headers gets those of the document again, without the one of the first page, and so does a section whose text has another width, such as a landscape one, with the headers made again for that width. Where the document has none of that kind, it gets an empty one.
- **The headers and footers of the HTML replace those of a reference document,** with its first and even pages. The reference document's are used where the HTML has none at all.
- **`<span data-field="page">` and `"pages"` are fields** (`PAGE` and `NUMPAGES`), anywhere in the document. Their text is the result Word shows until it updates them, which it does by itself in headers and footers. They are written with `w:fldChar` and the formatting on every run, since Word drops the formatting of the result of a `w:fldSimple` when it updates it.

### Table of contents

`Options.TOC` (CLI `-toc`, `-toc-levels`) adds a `TOC \o "1-N" \h \z \u` field, three levels unless set otherwise. It replaces the first element with `role="doc-toc"`, which is how pandoc and other generators mark the contents they write themselves; otherwise it goes at the start. Without the option such an element is ordinary content. Only that role is recognised: class names such as `toc` are too loose.

Word fills the field in when it is updated. Until then readers show its cached result, which the writer fills from the headings: one entry per heading, in the TOC 1 to TOC 9 styles, linking to a hidden `_Toc` bookmark on the heading, with no page numbers since the converter does no page layout. The entries are built in the writer from the model's heading paragraphs, so the reader needs no knowledge of them.

`w:updateFields` is not set. It would make Word ask, every time the file is opened, whether to update fields that refer to other files, which reads as a warning, and Word for the web and other readers ignore it. The cached entries already work as a table of contents; updating the field (F9, or Update Table) adds the page numbers.

### Syntax highlighting

Code that a highlighter has marked up is coloured by the page's theme stylesheet, which pages usually load from elsewhere and the converter then does not have. So token spans inside `pre` or `code` get colours from a small built-in palette: highlight.js classes (`hljs-keyword`, and highlight.js 11's `hljs-title class_`) and Prism's (`token keyword`). The palette is applied as a browser default, before author styles, so any colour the page's CSS gives a span wins, and so does an author's theme as a whole. Comments are also italic. The colours are our own, each with a contrast ratio of at least 4.5 on the code block's grey (a test checks this). Token classes outside code are left alone, since `token` is a common word, and nothing is applied when CSS is off. Raw code without markup is not tokenised.

### Footnotes

HTML has no footnotes; Markdown converters write a reference as a link to a list item in a notes section. The conventions recognised are the DPUB-ARIA roles and the common converters' classes:

| | Markup |
|---|---|
| Reference | `a[role~=doc-noteref]`, `a.footnote-ref`, `a[data-footnote-ref]`, `a[rel~=footnote]`, `sup.footnote-ref > a` |
| Notes section | `[role~=doc-endnotes]`, `.footnotes`, `.footnote`, `[data-footnotes]` on a section, div, aside, footer, list or nav |
| Note | an `li` in a notes section, or `[role~=doc-endnote]`, `[role~=doc-footnote]` |
| Back link (dropped) | `[role~=doc-backlink]`, `a.footnote-back`, `a.footnote-backref`, `a.reversefootnote`, `a[data-footnote-backref]` |

A prepass (`findNotes`) finds the notes and counts the references to each from outside the notes sections. At the first reference the note's content is converted into a Word footnote, in the footnote text style; the reference's own text is dropped, since Word numbers footnotes itself in the order of their references, which is the order they are created in. A later reference to the same note becomes the number in superscript, linking to a hidden bookmark at the first, since Word cannot show one footnote twice. A reference whose target is not a note is an ordinary link. A reference inside a note is kept as plain text: notes inside notes are flattened.

Notes that are referred to leave the body; a notes section goes when all its notes do, along with its rule and heading. Notes nobody refers to stay where they are, and so does their section. A note referred to only from content that is then hidden (`display: none`) is lost; telling that in the prepass would mean running the cascade twice.

`footnotes.xml` has the separator and continuation separator Word requires (ids -1 and 0, named in `settings.xml`) and its own relationships for links and pictures. The writer shares media files and the bookmark and drawing counters between parts (`pkgState`), and keeps relationships per part.

### Reference documents

`Options.Reference` (CLI `-reference`) takes a `.docx` whose look the output takes on. It is read by `internal/ooxml/reference.go`, the only part of the converter that reads OOXML.

- **Styles.** The output's `styles.xml` is the reference's, with its document defaults, latent styles and all its styles, plus those of our styles it lacks. Styles are matched by type and name, ignoring case, not by id, because a localized Word writes ids such as `berschrift1` for "heading 1" but keeps the name. Paragraphs, runs and tables are written with the reference's ids (`pkgState.sid`). One of ours whose id the reference uses for another style is renamed (`Quote_2`). Ours drop `w:default` where the reference has a default of that type.
- **Defaults win from the reference.** The body font, colour and size that the page's CSS would put into `docDefaults` are dropped, because a reference is how a caller says what the document should look like. Formatting the CSS puts on particular elements is still written directly; callers who want the reference alone can pass `CSSInlineOnly` or `CSSNone`.
- **Theme, fonts, lists.** The theme and font table are copied so that theme fonts and colours resolve. The reference's list definitions are kept whole, since its styles may point at them (numbered headings), and ours are numbered after its highest ids.
- **Headers and footers** of the reference's last section are copied with their relationships, and the section refers to them; `titlePg` and `evenAndOddHeaders` come along when the reference uses first-page or even-page headers. Fields such as `PAGE` keep working. Ids for bookmarks and pictures in our part start above the highest in the copied parts.
- **Page setup**: size, orientation, margins, header and footer distances and gutter from the reference's last section. `Options.Page` wins over the reference, and the reference over `@page`: the reference is the caller's choice, and a letterhead's margins are made to fit its header.
- **Copying.** Parts get new names of our own (`header1.xml`, `media/ref1.png`); nothing is copied by the reference's names. A part may relate to pictures and embedded fonts, which are copied, and to external links. A part that relates to anything else (a chart, an embedded object) is left out with a warning, since copying it would leave a relationship dangling. The rest of the reference, including its body text, is not used.
- **Untrusted input.** The reference comes from the caller, but it may come from anywhere. At most 4096 files, 16 MiB per part and 64 MiB read in all, measured while decompressing rather than taken from the zip's headers, so a zip bomb stops at the limit. Only the parts that are used are read. Each copied part must be well-formed XML; the styles and numbering parts must bind the `w` prefix on their root, because our additions are written with it. List ids above 2^20 are refused so ours stay in range. Anything wrong is an error wrapping `ErrReference`: a caller who passes a reference should hear that it was not used. `FuzzReference` and `FuzzReferenceParts` check that no reference makes the converter panic or write an invalid package.

### OOXML writing

XML is written directly into a buffer rather than through `encoding/xml`. The schema fixes the order of child elements almost everywhere, and writing by hand makes that order explicit and the writer fast. Characters XML cannot carry are removed. Output is deterministic: the same input and `Options.Created` give identical bytes.

## Checking the output

| Check | What it proves | How |
|---|---|---|
| Golden files | Output did not change by accident | `go test`; `go test -update .` after an intended change, then review the diff |
| Structural rules | Package is complete, XML well formed, relationships declared, cells end with a paragraph | `checkPackage` in the tests, also run by the fuzzer |
| Schema | Parts are valid WordprocessingML | `TestSchema`, needs `xmllint` and the schema (below) |
| Independent reader | Structure survives a round trip through another DOCX reader | Round-trip test, skips when the reader is not installed |
| Fuzzing | No panics, always a valid package | `go test -fuzz FuzzConvert .`; for reference documents `FuzzReference` (the zip) and `FuzzReferenceParts` (the XML inside it) |
| Hostile input | No quadratic blow-ups | `TestPathologicalInputs` |

### Fetching the schema

The ECMA-376 schema is published by Ecma International and is not redistributed here.

```
mkdir -p oracle/xsd && cd oracle/xsd
curl -LO https://ecma-international.org/wp-content/uploads/ECMA-376-4_5th_edition_december_2016.zip
unzip ECMA-376-4_5th_edition_december_2016.zip OfficeOpenXML-XMLSchema-Transitional.zip
unzip OfficeOpenXML-XMLSchema-Transitional.zip
```

The schema imports the `xml:` namespace without saying where to find it. Add a small `xml.xsd` declaring the `xml:space` and `xml:lang` attributes and point the two imports (in `wml.xsd` and `shared-math.xsd`) at it with `schemaLocation="xml.xsd"`.

`xmllint` comes with libxml2. On Windows, winget has no package for it; MSYS2 does (`pacman -S mingw-w64-ucrt-x86_64-libxml2`, then put `C:\msys64\ucrt64\bin` on `PATH`).

Besides the `testdata` inputs, `TestSchema` validates a document with footnotes, a table of contents, `@page`, cell padding and highlighted code, one with sections, headers and footers, and one made with a reference document. All the `word/*.xml` parts we write are checked; parts copied unchanged from a reference document are not.

### Not yet checked automatically

Opening the files in Microsoft Word, Google Docs and LibreOffice. Schema validity and a clean round trip are strong evidence, but they are not the same as Word rendering the file as intended. Do this by hand before a release, and after any change to layout, boxes, tables or images. Check more than one application, because they differ: Word for the web draws paragraph borders only beside each paragraph's text, so a box made of several bordered paragraphs broke apart while Google Docs drew it whole. That is why boxes of more than one paragraph are now tables.

## Roadmap

- **v0.2 (done):** footnotes, syntax highlighting, reference `.docx` (styles, numbering, headers and footers from a user's file), cell padding, table of contents field, `@page` size and margins.
- **Next:** footnote numbering formats, endnotes for notes the author marks as such, `@page :first` and margin boxes (#51).
- **Later:** text in the SVG fallback rendering, MathML to OMML, tracked changes from `<ins>`/`<del>`, an HTTP resource loader with limits.
