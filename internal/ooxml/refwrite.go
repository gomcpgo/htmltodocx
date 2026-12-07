package ooxml

import (
	"regexp"
	"strconv"
	"strings"
)

// sid returns the id under which a style of ours is written: with a
// reference document, the id of the reference's style of the same name.
func (s *pkgState) sid(id string) string {
	if m, ok := s.styleMap[id]; ok {
		return m
	}
	return id
}

var (
	styleIDAttr = regexp.MustCompile(`w:styleId="([^"]*)"`)
	styleRefs   = regexp.MustCompile(`(<w:(?:basedOn|next|link) w:val=")([^"]*)(")`)
	defaultAttr = regexp.MustCompile(` w:default="(?:1|true|on)"`)
)

// mergeStyles makes the styles part of a document written with a reference:
// the reference's styles, document defaults and latent styles, plus those
// of our styles that the reference lacks. Styles are matched by type and by
// name, ignoring case, since a localized Word gives built-in styles local
// ids ("berschrift1" for "heading 1") but keeps their names. It returns the
// part and the ids our styles are to be written with.
func mergeStyles(ref *xmlPart, ours []byte) ([]byte, map[string]string, error) {
	own, err := splitPart(ours, "styles")
	if err != nil {
		return nil, nil, err // our own output; cannot happen
	}
	byName := map[string]string{} // type and lower-case name to id
	ids := map[string]bool{}      // lower-case ids
	hasDefault := map[string]bool{}
	for _, ch := range ref.children {
		if ch.local != "style" {
			continue
		}
		typ, id := ch.attrs["type"], ch.attrs["styleId"]
		if typ == "" {
			typ = "paragraph"
		}
		if id == "" {
			continue
		}
		ids[strings.ToLower(id)] = true
		if ch.name != "" {
			if _, ok := byName[typ+"\x00"+strings.ToLower(ch.name)]; !ok {
				byName[typ+"\x00"+strings.ToLower(ch.name)] = id
			}
		}
		if v := ch.attrs["default"]; v == "1" || v == "true" || v == "on" {
			hasDefault[typ] = true
		}
	}
	idMap := map[string]string{}
	var added []xmlChild
	for _, ch := range own.children {
		if ch.local != "style" {
			continue
		}
		typ, id := ch.attrs["type"], ch.attrs["styleId"]
		if refID, ok := byName[typ+"\x00"+strings.ToLower(ch.name)]; ok {
			idMap[id] = refID
			continue
		}
		newID := id
		for n := 2; ids[strings.ToLower(newID)]; n++ {
			newID = id + "_" + strconv.Itoa(n)
		}
		ids[strings.ToLower(newID)] = true
		if newID != id {
			idMap[id] = newID
		}
		added = append(added, ch)
	}
	var b buf
	b.s(string(ref.data[:ref.end]))
	for _, ch := range added {
		x := string(own.data[ch.start:ch.end])
		x = styleIDAttr.ReplaceAllStringFunc(x, func(m string) string {
			id := styleIDAttr.FindStringSubmatch(m)[1]
			if n, ok := idMap[id]; ok {
				return `w:styleId="` + n + `"`
			}
			return m
		})
		x = styleRefs.ReplaceAllStringFunc(x, func(m string) string {
			p := styleRefs.FindStringSubmatch(m)
			if n, ok := idMap[p[2]]; ok {
				return p[1] + n + p[3]
			}
			return m
		})
		if hasDefault[ch.attrs["type"]] {
			x = defaultAttr.ReplaceAllString(x, "")
		}
		b.s(x)
	}
	b.s(string(ref.data[ref.end:]))
	return b.Bytes(), idMap, nil
}

// mergeNumbering makes the numbering part of a document written with a
// reference: the reference's definitions, which its styles may use, and
// ours after them, numbered from the reference's highest ids. Abstract
// definitions all come before the numbering instances, as the schema has
// it.
func mergeNumbering(ref *xmlPart, abstracts, nums []byte) []byte {
	p1, p2 := ref.end, -1
	for _, ch := range ref.children {
		if (ch.local == "num" || ch.local == "numIdMacAtCleanup") && p1 == ref.end {
			p1 = ch.start
		}
		if ch.local == "num" {
			p2 = ch.end
		}
	}
	if p2 < 0 {
		p2 = p1
	}
	var b buf
	b.s(string(ref.data[:p1]), string(abstracts), string(ref.data[p1:p2]), string(nums), string(ref.data[p2:]))
	return b.Bytes()
}
