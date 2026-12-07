package ooxml

import (
	"archive/zip"
	"bytes"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"path"
	"regexp"
	"strconv"
	"strings"
)

// A reference document lends the output its look: its styles, theme, fonts,
// list definitions, headers and footers, and page setup. It comes from the
// caller and is treated as untrusted: reading it is bounded in parts, bytes
// and work, and only the parts that are used are read. Its parts are copied
// as they are, with new names and relationships of our own; a part that
// relates to something we do not copy is left out.

// Limits on a reference document.
const (
	maxRefEntries  = 4096     // files in the zip
	maxRefPart     = 16 << 20 // uncompressed bytes of one part
	maxRefTotal    = 64 << 20 // uncompressed bytes read in all
	maxRefHdrFtr   = 6        // headers and footers (three of each)
	maxRefPartRels = 256      // relationships of a copied part
)

// ErrReference is returned, wrapped, when a reference document cannot be
// used.
var ErrReference = errors.New("reference document")

func refErr(format string, a ...any) error {
	return fmt.Errorf("%w: %s", ErrReference, fmt.Sprintf(format, a...))
}

// Relationship types and content types of the parts that are copied.
const (
	relOfficeDocument = "http://schemas.openxmlformats.org/officeDocument/2006/relationships/officeDocument"
	relTheme          = "http://schemas.openxmlformats.org/officeDocument/2006/relationships/theme"
	relFontTable      = "http://schemas.openxmlformats.org/officeDocument/2006/relationships/fontTable"
	relHeader         = "http://schemas.openxmlformats.org/officeDocument/2006/relationships/header"
	relFooter         = "http://schemas.openxmlformats.org/officeDocument/2006/relationships/footer"
	relFont           = "http://schemas.openxmlformats.org/officeDocument/2006/relationships/font"

	ctTheme     = "application/vnd.openxmlformats-officedocument.theme+xml"
	ctFontTable = "application/vnd.openxmlformats-officedocument.wordprocessingml.fontTable+xml"
	ctHeader    = "application/vnd.openxmlformats-officedocument.wordprocessingml.header+xml"
	ctFooter    = "application/vnd.openxmlformats-officedocument.wordprocessingml.footer+xml"
)

// copiedContentTypes are the files a copied part may relate to, by
// extension: pictures, and the obfuscated fonts a font table embeds.
var copiedContentTypes = map[string]string{
	"png": "image/png", "jpeg": "image/jpeg", "jpg": "image/jpeg", "gif": "image/gif",
	"bmp": "image/bmp", "tif": "image/tiff", "tiff": "image/tiff", "emf": "image/x-emf",
	"wmf": "image/x-wmf", "svg": "image/svg+xml",
	"odttf": "application/vnd.openxmlformats-officedocument.obfuscatedFont",
}

// Reference is a reference document, read and checked.
type Reference struct {
	Styles    *xmlPart // nil if the reference has none
	Numbering *refPart // nil if the reference has none
	Theme     *refPart
	FontTable *refPart
	HdrFtr    []*hdrFtr
	TitlePg   bool // the first page has its own header and footer
	EvenOdd   bool // even pages have their own header and footer

	// Page is the reference's page setup, in twips; a field is -1 where
	// the reference gives none.
	Page RefPage

	files    []refFile // files the copied parts relate to
	numParts *xmlPart  // the numbering part, split
	numAbs   int       // the next free abstract numbering id
	numMax   int       // the highest numbering id
	maxDraw  int       // highest drawing id in the copied parts
	maxBkmk  int       // highest bookmark id in the copied parts
	Warnings []string
}

// RefPage is a reference document's page setup, in twips; -1 means unset.
type RefPage struct {
	Width, Height                            int
	Landscape                                bool
	Top, Right, Bottom, Left, Header, Footer int
	Gutter                                   int
}

// refPart is a copied part: its XML, the name it gets in the output, and
// its relationships, retargeted at the output's names.
type refPart struct {
	name string // under word/
	data []byte
	rels []relationship
}

// hdrFtr is a header or footer and where it applies.
type hdrFtr struct {
	footer bool
	typ    string // "default", "first" or "even"
	part   *refPart
	rid    string // the output document's relationship to it
}

// refFile is a file a copied part relates to, such as a logo.
type refFile struct {
	name string // under word/
	ext  string
	data []byte
}

type refReader struct {
	files map[string]*zip.File
	read  int64
	ref   *Reference
	// copied maps a source file to its name in the output, so a logo
	// used by two headers is copied once.
	copied map[string]string
}

// ReadReference reads a reference document.
func ReadReference(data []byte) (*Reference, error) {
	zr, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		return nil, refErr("not a zip file: %v", err)
	}
	if len(zr.File) > maxRefEntries {
		return nil, refErr("more than %d files", maxRefEntries)
	}
	r := &refReader{
		files:  map[string]*zip.File{},
		ref:    &Reference{Page: unsetPage()},
		copied: map[string]string{},
	}
	for _, f := range zr.File {
		name := strings.TrimPrefix(f.Name, "/")
		if _, dup := r.files[strings.ToLower(name)]; !dup {
			r.files[strings.ToLower(name)] = f
		}
	}
	rootRels, err := r.rels("", "_rels/.rels")
	if err != nil {
		return nil, err
	}
	var main string
	for _, rel := range rootRels {
		if rel.typ == relOfficeDocument && !rel.external {
			main = rel.target
			break
		}
	}
	if main == "" {
		return nil, refErr("no main document; is it a .docx file?")
	}
	docRels, err := r.rels(path.Dir(main), relsName(main))
	if err != nil {
		return nil, err
	}
	byID := map[string]relationship{}
	for _, rel := range docRels {
		byID[rel.id] = rel
		if rel.external {
			continue
		}
		switch rel.typ {
		case relStyles:
			data, err := r.part(rel.target)
			if err != nil {
				return nil, err
			}
			if r.ref.Styles, err = splitPart(data, "styles"); err != nil {
				return nil, refErr("%s: %v", rel.target, err)
			}
		case relNumbering:
			r.ref.Numbering, err = r.copyPart(rel.target, "numbering.xml")
		case relTheme:
			r.ref.Theme, err = r.copyPart(rel.target, "theme/theme1.xml")
		case relFontTable:
			r.ref.FontTable, err = r.copyPart(rel.target, "fontTable.xml")
		case relSettings:
			var data []byte
			if data, err = r.part(rel.target); err == nil {
				r.ref.EvenOdd, err = hasEvenAndOdd(data)
			}
		}
		if err != nil {
			return nil, err
		}
	}
	if r.ref.Numbering != nil {
		if np, err := splitPart(r.ref.Numbering.data, "numbering"); err != nil {
			return nil, refErr("numbering: %v", err)
		} else if r.ref.numAbs, r.ref.numMax, err = numberingIDs(np); err != nil {
			return nil, refErr("numbering: %v", err)
		} else {
			r.ref.numParts = np
		}
	}
	doc, err := r.part(main)
	if err != nil {
		return nil, err
	}
	sect, err := finalSectPr(doc)
	if err != nil {
		return nil, refErr("%s: %v", main, err)
	}
	r.ref.Page = sect.page
	r.ref.TitlePg = sect.titlePg
	for _, hr := range sect.refs {
		if len(r.ref.HdrFtr) >= maxRefHdrFtr {
			break
		}
		rel, ok := byID[hr.rid]
		want := relHeader
		if hr.footer {
			want = relFooter
		}
		if !ok || rel.external || rel.typ != want {
			continue
		}
		kind := "header"
		if hr.footer {
			kind = "footer"
		}
		p, err := r.copyPart(rel.target, kind+strconv.Itoa(len(r.ref.HdrFtr)+1)+".xml")
		if err != nil {
			return nil, err
		}
		if p != nil {
			r.ref.HdrFtr = append(r.ref.HdrFtr, &hdrFtr{footer: hr.footer, typ: hr.typ, part: p})
		}
	}
	return r.ref, nil
}

// relsName returns the name of the relationships part of a part.
func relsName(part string) string {
	return path.Join(path.Dir(part), "_rels", path.Base(part)+".rels")
}

// part reads a part, within the limits.
func (r *refReader) part(name string) ([]byte, error) {
	f := r.files[strings.ToLower(name)]
	if f == nil {
		return nil, refErr("%s is missing", name)
	}
	rc, err := f.Open()
	if err != nil {
		return nil, refErr("%s: %v", name, err)
	}
	defer rc.Close()
	// The sizes in the zip are not trusted: read one byte past the limit
	// to see whether there is more.
	limit := min(int64(maxRefPart), int64(maxRefTotal)-r.read)
	data, err := io.ReadAll(io.LimitReader(rc, limit+1))
	if err != nil {
		return nil, refErr("%s: %v", name, err)
	}
	if int64(len(data)) > limit {
		return nil, refErr("%s is too large", name)
	}
	r.read += int64(len(data))
	return data, nil
}

// rels reads a relationships part, resolving internal targets against dir.
// A missing relationships part is the same as an empty one.
func (r *refReader) rels(dir, name string) ([]relationship, error) {
	if r.files[strings.ToLower(name)] == nil {
		return nil, nil
	}
	data, err := r.part(name)
	if err != nil {
		return nil, err
	}
	var x struct {
		Rels []struct {
			ID     string `xml:"Id,attr"`
			Type   string `xml:"Type,attr"`
			Target string `xml:"Target,attr"`
			Mode   string `xml:"TargetMode,attr"`
		} `xml:"Relationship"`
	}
	if err := xml.Unmarshal(data, &x); err != nil {
		return nil, refErr("%s: %v", name, err)
	}
	out := make([]relationship, 0, len(x.Rels))
	for _, rel := range x.Rels {
		external := strings.EqualFold(rel.Mode, "External")
		target := rel.Target
		if !external {
			if strings.HasPrefix(target, "/") {
				target = path.Clean(target[1:])
			} else {
				target = path.Join(dir, target)
			}
		}
		out = append(out, relationship{id: rel.ID, typ: rel.Type, target: target, external: external})
	}
	return out, nil
}

var (
	drawingIDs  = regexp.MustCompile(`<wp:docPr id="(\d{1,9})"`)
	bookmarkIDs = regexp.MustCompile(`<w:bookmarkStart w:id="(\d{1,9})"`)
)

// copyPart reads a part to copy, under the name it gets in the output, with
// the files it relates to. It returns nil, with a warning, if the part
// relates to something that is not copied, since the copy would then refer
// to a relationship that does not exist.
func (r *refReader) copyPart(src, name string) (*refPart, error) {
	data, err := r.part(src)
	if err != nil {
		return nil, err
	}
	if err := checkXML(data); err != nil {
		return nil, refErr("%s: %v", src, err)
	}
	srcRels, err := r.rels(path.Dir(src), relsName(src))
	if err != nil {
		return nil, err
	}
	if len(srcRels) > maxRefPartRels {
		r.ref.Warnings = append(r.ref.Warnings, src+" has too many relationships and was left out")
		return nil, nil
	}
	p := &refPart{name: name, data: data}
	for _, rel := range srcRels {
		if rel.external {
			p.rels = append(p.rels, rel)
			continue
		}
		ext := strings.ToLower(strings.TrimPrefix(path.Ext(rel.target), "."))
		if _, known := copiedContentTypes[ext]; !known || (rel.typ != relImage && rel.typ != relFont) {
			r.ref.Warnings = append(r.ref.Warnings, fmt.Sprintf("%s was left out: it uses %s, which is not copied", src, path.Base(rel.target)))
			return nil, nil
		}
		out, ok := r.copied[rel.target]
		if !ok {
			fdata, err := r.part(rel.target)
			if err != nil {
				return nil, err
			}
			dir := "media"
			if rel.typ == relFont {
				dir = "fonts"
			}
			out = dir + "/ref" + strconv.Itoa(len(r.ref.files)+1) + "." + ext
			r.ref.files = append(r.ref.files, refFile{name: out, ext: ext, data: fdata})
			r.copied[rel.target] = out
		}
		// Targets are relative to the part's folder in the output.
		target := out
		if dir := path.Dir(name); dir != "." {
			target = strings.Repeat("../", strings.Count(dir, "/")+1) + out
		}
		p.rels = append(p.rels, relationship{id: rel.id, typ: rel.typ, target: target})
	}
	for _, re := range []*regexp.Regexp{drawingIDs, bookmarkIDs} {
		for _, m := range re.FindAllSubmatch(data, -1) {
			n, _ := strconv.Atoi(string(m[1]))
			if re == drawingIDs {
				r.ref.maxDraw = max(r.ref.maxDraw, n)
			} else {
				r.ref.maxBkmk = max(r.ref.maxBkmk, n)
			}
		}
	}
	return p, nil
}

// checkXML reports whether data is well-formed XML.
func checkXML(data []byte) error {
	d := xml.NewDecoder(bytes.NewReader(data))
	for {
		_, err := d.Token()
		if err == io.EOF {
			return nil
		}
		if err != nil {
			return err
		}
	}
}

// hasEvenAndOdd reports whether a settings part turns on separate headers
// for even pages.
func hasEvenAndOdd(data []byte) (bool, error) {
	d := xml.NewDecoder(bytes.NewReader(data))
	for {
		tok, err := d.Token()
		if err == io.EOF {
			return false, nil
		}
		if err != nil {
			return false, refErr("settings: %v", err)
		}
		if se, ok := tok.(xml.StartElement); ok && se.Name.Space == nsW && se.Name.Local == "evenAndOddHeaders" {
			return onOff(se), nil
		}
	}
}

// onOff reads an on/off property: present means on, unless its val says
// otherwise.
func onOff(se xml.StartElement) bool {
	for _, a := range se.Attr {
		if a.Name.Space == nsW && a.Name.Local == "val" {
			switch a.Value {
			case "0", "false", "off":
				return false
			}
		}
	}
	return true
}

type hdrFtrRef struct {
	footer bool
	typ    string
	rid    string
}

type sectInfo struct {
	page    RefPage
	titlePg bool
	refs    []hdrFtrRef
}

// finalSectPr reads the section properties of the last section, which are
// the body's last child.
func finalSectPr(data []byte) (sectInfo, error) {
	info := sectInfo{page: unsetPage()}
	d := xml.NewDecoder(bytes.NewReader(data))
	var stack []string
	for {
		tok, err := d.Token()
		if err == io.EOF {
			return info, nil
		}
		if err != nil {
			return info, err
		}
		switch t := tok.(type) {
		case xml.StartElement:
			if t.Name.Space == nsW && t.Name.Local == "sectPr" && len(stack) == 2 && stack[1] == "body" {
				info = sectInfo{page: unsetPage()}
				if err := readSectPr(d, &info); err != nil {
					return info, err
				}
				continue
			}
			stack = append(stack, t.Name.Local)
		case xml.EndElement:
			if len(stack) > 0 {
				stack = stack[:len(stack)-1]
			}
		}
	}
}

func readSectPr(d *xml.Decoder, info *sectInfo) error {
	depth := 0
	for {
		tok, err := d.Token()
		if err != nil {
			return err
		}
		switch t := tok.(type) {
		case xml.StartElement:
			depth++
			if depth != 1 || t.Name.Space != nsW {
				continue
			}
			attrs := map[string]string{}
			rid := ""
			for _, a := range t.Attr {
				switch a.Name.Space {
				case nsW:
					attrs[a.Name.Local] = a.Value
				case nsR:
					if a.Name.Local == "id" {
						rid = a.Value
					}
				}
			}
			twips := func(key string, lo int) int {
				v, err := strconv.Atoi(attrs[key])
				if err != nil {
					return -1
				}
				return max(lo, min(v, maxPageSide))
			}
			switch t.Name.Local {
			case "headerReference", "footerReference":
				typ := attrs["type"]
				switch typ {
				case "", "default":
					typ = "default"
				case "first", "even":
				default:
					continue
				}
				info.refs = append(info.refs, hdrFtrRef{footer: t.Name.Local == "footerReference", typ: typ, rid: rid})
			case "pgSz":
				info.page.Width, info.page.Height = twips("w", minPageSide), twips("h", minPageSide)
				info.page.Landscape = attrs["orient"] == "landscape"
			case "pgMar":
				p := &info.page
				p.Top, p.Right, p.Bottom, p.Left = twips("top", 0), twips("right", 0), twips("bottom", 0), twips("left", 0)
				p.Header, p.Footer, p.Gutter = twips("header", 0), twips("footer", 0), twips("gutter", 0)
			case "titlePg":
				info.titlePg = onOff(t)
			}
		case xml.EndElement:
			if depth == 0 {
				return nil
			}
			depth--
		}
	}
}

// Bounds of a page side, in twips: one inch, and the 22 inches Word allows.
const (
	minPageSide = 1440
	maxPageSide = 31680
)

// xmlPart is a part split into its children, so that they can be matched
// and others added.
type xmlPart struct {
	data     []byte
	children []xmlChild
	end      int // offset of the root's end tag
}

// xmlChild is a child element of the root.
type xmlChild struct {
	local      string
	start, end int               // byte range in data
	attrs      map[string]string // its w: attributes
	name       string            // the w:val of its w:name child, for styles
}

// splitPart splits a part whose root is w:<root> into the root's children.
// The root must bind the prefix w to the WordprocessingML namespace, since
// added children are written with it.
func splitPart(data []byte, root string) (*xmlPart, error) {
	p := &xmlPart{data: data}
	d := xml.NewDecoder(bytes.NewReader(data))
	depth := 0
	var cur *xmlChild
	for {
		off := int(d.InputOffset())
		tok, err := d.Token()
		if err == io.EOF {
			break
		}
		if err != nil {
			return nil, err
		}
		switch t := tok.(type) {
		case xml.StartElement:
			depth++
			switch depth {
			case 1:
				if t.Name.Space != nsW || t.Name.Local != root {
					return nil, fmt.Errorf("the root is not w:%s", root)
				}
				bound := false
				for _, a := range t.Attr {
					if a.Name.Space == "xmlns" && a.Name.Local == "w" && a.Value == nsW {
						bound = true
					}
				}
				if !bound {
					return nil, errors.New("the w prefix is not bound on the root")
				}
			case 2:
				p.children = append(p.children, xmlChild{local: t.Name.Local, start: off, attrs: map[string]string{}})
				cur = &p.children[len(p.children)-1]
				if t.Name.Space != nsW {
					cur.local = ""
				}
				for _, a := range t.Attr {
					if a.Name.Space == nsW {
						cur.attrs[a.Name.Local] = a.Value
					}
				}
			case 3:
				if t.Name.Space == nsW && t.Name.Local == "name" {
					for _, a := range t.Attr {
						if a.Name.Space == nsW && a.Name.Local == "val" {
							cur.name = a.Value
						}
					}
				}
			}
		case xml.EndElement:
			switch depth {
			case 1:
				p.end = off
			case 2:
				cur.end = int(d.InputOffset())
			}
			depth--
		}
	}
	if p.end == 0 || !bytes.HasPrefix(data[p.end:], []byte("</")) {
		return nil, errors.New("no root element with an end tag")
	}
	return p, nil
}

func unsetPage() RefPage {
	return RefPage{Width: -1, Height: -1, Top: -1, Right: -1, Bottom: -1, Left: -1, Header: -1, Footer: -1, Gutter: -1}
}

// maxRefNumID bounds the list ids of a reference, so that ours, numbered
// after them, stay in range.
const maxRefNumID = 1 << 20

// numberingIDs returns the next free abstract numbering id and the highest
// numbering id of a numbering part.
func numberingIDs(p *xmlPart) (nextAbs, maxNum int, err error) {
	for _, ch := range p.children {
		var key string
		switch ch.local {
		case "abstractNum":
			key = "abstractNumId"
		case "num":
			key = "numId"
		default:
			continue
		}
		v, err := strconv.Atoi(ch.attrs[key])
		if err != nil || v < 0 || v > maxRefNumID {
			return 0, 0, fmt.Errorf("bad %s %q", key, ch.attrs[key])
		}
		if key == "numId" {
			maxNum = max(maxNum, v)
		} else {
			nextAbs = max(nextAbs, v+1)
		}
	}
	return nextAbs, maxNum, nil
}
