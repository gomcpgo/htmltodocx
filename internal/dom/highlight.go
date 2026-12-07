package dom

import (
	"strings"

	"golang.org/x/net/html"

	"github.com/gomcpgo/htmltodocx/internal/model"
)

// Syntax highlighting. Code that a highlighter has marked up, such as
// highlight.js (<span class="hljs-keyword">) or Prism (<span class="token
// keyword">), is coloured by the page's theme stylesheet, which pages often
// link from elsewhere and the converter then does not have. So token spans
// inside code get colours from a small built-in palette, as browser
// defaults: any colour the page's own CSS gives them wins.
//
// The palette is our own, chosen to read well on white and on the light grey
// of code blocks (each colour has a contrast ratio of at least 4.5 there).

// tokenKind is a kind of token, which picks a colour.
type tokenKind uint8

const (
	tokNone tokenKind = iota
	tokKeyword
	tokString
	tokComment
	tokNumber
	tokFunction
	tokType
	tokVariable
	tokTag
	tokAttr
	tokMeta
	tokAdded
	tokDeleted
	tokEmphasis
	tokStrong
)

var tokenColors = [...]string{
	tokKeyword:  "8A2BA6", // purple
	tokString:   "1E7B34", // green
	tokComment:  "6A6F75", // grey, and italic
	tokNumber:   "A04A00", // orange
	tokFunction: "1F5FAD", // blue
	tokType:     "0B7A80", // teal
	tokVariable: "A3263F", // red
	tokTag:      "1F5FAD",
	tokAttr:     "A04A00",
	tokMeta:     "6A6F75",
	tokAdded:    "1E7B34",
	tokDeleted:  "B3261E",
}

// hljsKinds maps highlight.js classes, without the "hljs-" prefix.
var hljsKinds = map[string]tokenKind{
	"keyword": tokKeyword, "selector-tag": tokKeyword, "doctag": tokKeyword,
	"meta-keyword": tokKeyword, "section": tokFunction,
	"string": tokString, "regexp": tokString, "char": tokString, "link": tokString,
	"meta-string": tokString, "symbol": tokString, "template-tag": tokString,
	"comment": tokComment, "quote": tokComment,
	"number": tokNumber, "literal": tokNumber, "bullet": tokNumber,
	"title": tokFunction, "function": tokFunction,
	"type": tokType, "built_in": tokType, "class": tokType, "builtin-name": tokType,
	"variable": tokVariable, "template-variable": tokVariable, "params": tokVariable,
	"property": tokVariable, "selector-id": tokVariable, "selector-class": tokVariable,
	"name": tokTag, "tag": tokTag,
	"attr": tokAttr, "attribute": tokAttr, "selector-attr": tokAttr, "selector-pseudo": tokAttr,
	"meta":     tokMeta,
	"addition": tokAdded, "deletion": tokDeleted,
	"emphasis": tokEmphasis, "strong": tokStrong,
}

// prismKinds maps Prism token types, the classes beside "token".
var prismKinds = map[string]tokenKind{
	"keyword": tokKeyword, "atrule": tokKeyword, "important": tokKeyword, "rule": tokKeyword,
	"string": tokString, "char": tokString, "regex": tokString, "attr-value": tokString,
	"url": tokString, "template-string": tokString, "symbol": tokString,
	"comment": tokComment, "prolog": tokComment, "doctype": tokComment, "cdata": tokComment,
	"number": tokNumber, "boolean": tokNumber, "constant": tokNumber,
	"function": tokFunction, "function-name": tokFunction,
	"class-name": tokType, "builtin": tokType, "namespace": tokType,
	"variable": tokVariable, "property": tokVariable, "parameter": tokVariable,
	"tag": tokTag, "selector": tokTag,
	"attr-name": tokAttr, "entity": tokAttr,
	"inserted": tokAdded, "deleted": tokDeleted,
	"italic": tokEmphasis, "bold": tokStrong,
}

// tokenKindOf returns the kind of token an element's classes mark, if any.
func tokenKindOf(n *html.Node) tokenKind {
	cls := attr(n, "class")
	if cls == "" {
		return tokNone
	}
	fields := strings.Fields(cls)
	prism, kind := false, tokNone
	var prismKind tokenKind
	for _, f := range fields {
		if f == "token" {
			prism = true
			continue
		}
		if name, ok := strings.CutPrefix(f, "hljs-"); ok {
			if k := hljsKinds[name]; k != tokNone && kind == tokNone {
				kind = k
			}
			continue
		}
		if k := prismKinds[f]; k != tokNone && prismKind == tokNone {
			prismKind = k
		}
	}
	// highlight.js 11 writes class names as "hljs-title class_" and
	// "hljs-title function_".
	if kind == tokFunction && strings.Contains(" "+cls+" ", " class_ ") {
		kind = tokType
	}
	if kind == tokNone && prism {
		kind = prismKind
	}
	return kind
}

// highlightDefaults gives a token span inside code its palette colour.
// parent is the style the span inherits, which says whether it is in code.
func highlightDefaults(n *html.Node, st, parent *style) {
	if !parent.code && parent.ws != wsPre {
		return
	}
	switch k := tokenKindOf(n); k {
	case tokNone:
	case tokEmphasis:
		st.italic = model.On
	case tokStrong:
		st.bold = model.On
	default:
		st.color, st.colorA = tokenColors[k], 0
		if k == tokComment {
			st.italic = model.On
		}
	}
}
