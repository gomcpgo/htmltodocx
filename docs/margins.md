# Margins

How CSS margins on blocks become Word paragraph spacing and indents (issue #11). `design.md` has the other design decisions.

## The problem

CSS and Word combine the space between two blocks in nearly the same way, but a margin of CSS can come from more places.

- **CSS collapses vertical margins.** Between two blocks the larger margin wins: a paragraph with `margin-bottom: 12pt` followed by one with `margin-top: 24pt` are 24pt apart, not 36pt. With negative margins, the distance is the largest positive margin plus the most negative one. A container without a border, padding or background does not hold its margins apart from its children's: its top margin combines with that of its first child, and its bottom margin with that of its last child.
- **Word leaves the larger of the two spaces.** A paragraph with 20pt after it and one with 30pt before it are 30pt apart. This was measured in Word 16, in documents of compatibility modes 11, 12, 14 and 15. LibreOffice does the same with our files. Contextual spacing takes away a paragraph's own space towards a neighbour of the same style.

So the margins of two paragraphs can be written as they are. What remains for the converter is to find the margins that meet there, to take care of negative ones, which Word does not have, and of tables, which have no spacing in Word.

An earlier version of this document said that Word adds the two up, and the second paragraph got only what the first one left out. Gaps came out too small in Word where the second margin was the larger one (issue #36).

## Decision 1: only margins from the author's CSS are followed

A browser's default stylesheet gives `p`, headings, lists, `blockquote` and a few other elements margins of their own (1em above and below a paragraph). These defaults are not applied. Where the author's CSS sets no margin, the spacing of the Word style stands in for it: 8pt after a paragraph, the larger space before a heading, and so on. Where the author's CSS sets a margin, it is followed, including an explicit zero and including resets such as `* { margin: 0 }` or `p { margin: 0 }`.

Why:

- A document without CSS keeps the look of a Word document and its output does not change. Its files stay small, since no paragraph repeats spacing its style already gives.
- Following resets matches what the author sees. A page that starts with `* { margin: 0 }` and then sets `p { margin-bottom: 12px }` comes out as in the browser. A page that resets margins and sets nothing else is just as tight in the browser.

Alternatives that were not taken:

- **Ignoring zeros that come from `*` rules**, to guard against the reset at the top of many generated pages. It adds space the author removed on purpose, and `* { margin: 0 }` and `p { margin: 0 }` mean the same thing to a paragraph, so treating them differently would be arbitrary.
- **Applying the browser's default margins too.** Every document would change, every paragraph would carry spacing of its own, and the Word look would be lost.

Known consequence: a page that removes margins and spaces its text by some means the converter does not translate comes out tighter than in the browser. That is a gap in the other feature, and is fixed there.

## Decision 2: each paragraph gets its own margins

Where at least one of two neighbouring blocks has a margin from CSS on the side they share:

1. The bottom of the first block combines the CSS `margin-bottom` of every element that ends with it: its own element and the containers around it. Unless its own element sets one, the space after its Word style joins them, standing in for the browser's default margin of that element. The top of the second block is found the same way from `margin-top` and the space before its style. So `.card { margin-bottom: 0 }` around an unstyled paragraph keeps the paragraph's 8pt, as a browser keeps its 1em, while `p { margin-bottom: 0 }` removes it.
2. The first paragraph gets its bottom as its space after, and the second its top as its space before. Word then leaves the larger one.
3. Word cannot write a negative space, so it is 0. Where a negative margin makes the distance smaller than one of the two (the largest positive margin plus the most negative one, and never less than zero), that one is made as small as the distance.

Where neither block has a CSS margin on that side, the spacing of their styles stays as it is, and Word leaves the larger one.

Examples, with the Normal style's 8pt after and Heading 2's 14pt before:

| First block | Second block | Distance | Written: after, before |
|---|---|---|---|
| `p` | `p` | (no CSS) 8pt | nothing, the styles' 8 and 0 |
| `p` | `p` with `margin-top: 24pt` | 24pt | 8, 24 |
| `p` with `margin-bottom: 24pt` | `p` with `margin-top: 12pt` | 24pt | 24, 12 |
| `p` with `margin-bottom: 0` | `p` | 0 | 0, 0 |
| `p` with `margin-bottom: 12pt` | `h2` | 14pt | 12, 14 |
| `p` with `margin-bottom: 30pt` | `p` with `margin-top: -10pt` | 20pt | 20, 0 |

A value that is equal to the style's is not written, so files stay small. Moving a paragraph in Word takes its own spacing along, as moving the element in the HTML would.

The spacing of the Word styles is needed on both sides of the converter, so it lives in `internal/model`, as the font sizes and names do. With a reference document, whose styles may space paragraphs differently, the converter still counts with the built-in values.

The margins are recorded while the document is converted, and the spacing is written once a list of blocks is complete: the body, a table cell, a box drawn as a table, a footnote (`internal/dom/margins.go`).

Further rules that follow from the same principle:

- **Containers.** The margins of a container without a border, padding or background combine with those of its first and last child, as in CSS, and the result lands on the first and last paragraph.
- **Boxes and table cells.** A block drawn with a border or background, and a table cell, keep the margins of what is inside them apart from those outside.
- **Tables.** Word cannot put spacing on a table, so a table's margins go on the paragraphs around it. A CSS margin there replaces the fixed 8pt that a paragraph after a table otherwise gets.
- **List items.** List paragraphs use contextual spacing, which would hide spacing between items. An item with a CSS margin turns it off for itself.
- **Shaded blocks.** Where a spacer paragraph keeps two shaded blocks apart, the space above it and the space below it add up, since they no longer meet. There the second block gets only what the first one leaves out of the distance.

## Horizontal margins

- `margin-right` becomes the right indent (`w:ind w:right`), as `margin-left` already becomes the left one. `auto` keeps its present meaning, for centring.
- Word's left and right indents are the start and end side of a right-to-left paragraph (`w:bidi`). So on a paragraph with `dir="rtl"`, CSS `margin-right` is written as `w:left` and `margin-left` as `w:right`. `margin-inline-start` and `margin-inline-end` are the start and end side in both directions.
- Percentages refer to the width of the containing block and are ignored, as for padding.
