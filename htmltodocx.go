// Package htmltodocx converts HTML to Word documents (.docx).
//
// It is pure Go and runs no external programs. The conversion maps HTML
// structure onto real Word structure (heading styles, numbered lists,
// tables with merged cells, hyperlinks, bookmarks, embedded images) and maps
// a practical subset of CSS onto Word formatting.
//
//	var out bytes.Buffer
//	err := htmltodocx.Convert(ctx, strings.NewReader(html), &out, nil)
//
// HTML is treated as untrusted input: the package never reads files or
// opens network connections on its own. Images referenced by URL or path
// are embedded only if the caller supplies a [ResourceLoader].
package htmltodocx

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"

	"golang.org/x/net/html"
	"golang.org/x/net/html/charset"

	"github.com/gomcpgo/htmltodocx/internal/dom"
	"github.com/gomcpgo/htmltodocx/internal/model"
	"github.com/gomcpgo/htmltodocx/internal/ooxml"
)

// Twips is a length in twentieths of a point, the unit Word uses for page
// geometry. There are 1440 twips to the inch.
type Twips int

// Inch is one inch in twips, for building lengths: 2 * htmltodocx.Inch.
const Inch Twips = 1440

// Mm converts millimetres to twips.
func Mm(mm float64) Twips { return Twips(mm*1440/25.4 + 0.5) }

// PageSize is the size of the paper in portrait orientation.
type PageSize struct {
	Width  Twips
	Height Twips
}

// Common paper sizes.
var (
	A4     = PageSize{11906, 16838}
	Letter = PageSize{12240, 15840}
	Legal  = PageSize{12240, 20160}
)

// Margins are the page margins.
type Margins struct {
	Top, Right, Bottom, Left Twips
}

// Page describes the page setup. What is left at its zero value is taken
// from the document's CSS @page rules (size and margin, in absolute units)
// when CSS is fully applied, and otherwise defaults to A4 portrait with one
// inch margins. Fields that are set win over @page.
type Page struct {
	Size PageSize // zero means @page's size, else A4
	// Landscape turns the page. When false, @page may still ask for
	// landscape, with "size: landscape" or a size whose width is larger.
	Landscape bool
	Margins   Margins // all zero means @page's margins, else one inch
}

// CSSMode selects how much CSS is honoured.
type CSSMode int

const (
	// CSSAll applies <style> elements, linked stylesheets (when a
	// ResourceLoader is set) and style attributes. This is the default.
	CSSAll CSSMode = iota
	// CSSInlineOnly applies style attributes only.
	CSSInlineOnly
	// CSSNone ignores CSS; only HTML semantics are converted.
	CSSNone
)

// ResourceLoader fetches an image or stylesheet the document refers to.
// The URL has been resolved against Options.BaseURL when one is set;
// otherwise it is passed as written in the HTML. data: URIs are decoded by
// the package and never reach the loader.
//
// A loader decides what the conversion may read, so it should refuse
// anything it does not want fetched on behalf of untrusted HTML.
type ResourceLoader func(ctx context.Context, url string) ([]byte, error)

// Warning reports something that could not be converted faithfully.
type Warning struct {
	// Code is a short stable category such as "image" or "table".
	Code string
	// Message describes what happened.
	Message string
}

func (w Warning) String() string { return w.Code + ": " + w.Message }

// Options configures a conversion. A nil *Options means all defaults.
type Options struct {
	// Page is the page setup.
	Page Page

	// CSS selects how much CSS is applied.
	CSS CSSMode

	// Reference, if set, is a .docx file whose look the output takes on: its
	// styles (matched by name, so the ones the converter uses take the
	// reference's formatting), document defaults, theme, fonts, list
	// definitions, headers and footers, and page setup. Page settings in
	// Options still win over the reference's, and the reference's win over
	// the document's CSS @page rules. Convert returns an error wrapping
	// ErrReference if the file cannot be used.
	Reference []byte

	// TOC adds a table of contents built from the headings: a field that
	// Word fills in with page numbers when it is updated, with one linked
	// entry per heading already in place for readers that do not update
	// fields. It replaces the first element with role="doc-toc", if there
	// is one, and otherwise goes at the start of the document.
	TOC bool

	// TOCLevels is how many heading levels the table of contents lists,
	// from 1 to 9; 0 means 3.
	TOCLevels int

	// BaseURL resolves relative links, image sources and stylesheet
	// references. When it is empty a <base href> in the document is used if
	// present; otherwise references are left as written.
	BaseURL string

	// Resources loads images and stylesheets. When it is nil only data:
	// URIs are embedded; other images are replaced by their alt text.
	Resources ResourceLoader

	// Warn, if set, is called for each thing that was dropped or
	// approximated. Identical warnings are reported once.
	Warn func(Warning)

	// Created is the creation time recorded in the document. The zero value
	// means the current time; set it to get byte-for-byte reproducible
	// output.
	Created time.Time
}

// Convert reads HTML from r and writes a .docx document to w.
//
// The input may be a full document or a fragment, and need not be well
// formed: it is parsed the way browsers parse HTML. Its character encoding
// is detected from a byte order mark or <meta charset>, defaulting to UTF-8.
//
// Convert returns an error only if reading, writing or ctx fails. Markup it
// cannot represent is degraded to plain text rather than rejected.
func Convert(ctx context.Context, r io.Reader, w io.Writer, opts *Options) error {
	var o Options
	if opts != nil {
		o = *opts
	}

	utf8r, err := charset.NewReader(r, "")
	if err != nil && err != io.EOF {
		return fmt.Errorf("htmltodocx: reading input: %w", err)
	}
	if utf8r == nil {
		utf8r = strings.NewReader("")
	}
	// Scripting is treated as disabled so that <noscript> content, the
	// fallback meant for static readers, is parsed as markup.
	root, err := html.ParseWithOptions(utf8r, html.ParseOptionEnableScripting(false))
	if err != nil {
		return fmt.Errorf("htmltodocx: parsing HTML: %w", err)
	}
	if err := ctx.Err(); err != nil {
		return err
	}

	var ref *ooxml.Reference
	if len(o.Reference) > 0 {
		if ref, err = ooxml.ReadReference(o.Reference); err != nil {
			return fmt.Errorf("htmltodocx: %w", err)
		}
		if o.Warn != nil {
			for _, msg := range ref.Warnings {
				o.Warn(Warning{"reference", msg})
			}
		}
	}

	// The page is settled once the document's stylesheets are read, since
	// their @page rules count where Options leaves something unset.
	var wopt ooxml.Options
	dopt := dom.Options{
		CSS:       int(o.CSS),
		TOCLevels: tocLevels(o),
		Page: func(pc model.PageCSS) (int, int) {
			wopt.Page = pageOptions(o.Page, withReference(pc, ref))
			if ref != nil {
				wopt.Reference = ref
				if p := ref.Page; p.Header >= 0 && p.Footer >= 0 {
					wopt.HeaderDist, wopt.FooterDist = p.Header, p.Footer
				}
				wopt.Gutter = max(ref.Page.Gutter, 0)
			}
			return textArea(wopt.Page)
		},
		NamedPage: func(name string, pc model.PageCSS) (int, int) {
			p := namedPage(wopt.Page, pc)
			if wopt.Named == nil {
				wopt.Named = map[string]ooxml.Page{}
			}
			wopt.Named[name] = p
			return textArea(p)
		},
	}
	if o.BaseURL != "" {
		u, err := url.Parse(o.BaseURL)
		if err != nil {
			return fmt.Errorf("htmltodocx: invalid BaseURL: %w", err)
		}
		dopt.BaseURL = u
	}
	if o.Resources != nil {
		dopt.Load = o.Resources
	}
	if o.Warn != nil {
		dopt.Warn = func(code, msg string) { o.Warn(Warning{code, msg}) }
	}

	doc, err := dom.Convert(ctx, root, dopt)
	if err != nil {
		return err
	}
	wopt.Created = o.Created
	if wopt.Created.IsZero() {
		wopt.Created = time.Now()
	}
	if err := ooxml.Write(w, doc, wopt); err != nil {
		return fmt.Errorf("htmltodocx: writing document: %w", err)
	}
	return nil
}

// ConvertString converts an HTML string and returns the .docx bytes.
func ConvertString(ctx context.Context, htmlText string, opts *Options) ([]byte, error) {
	var out bytes.Buffer
	if err := Convert(ctx, strings.NewReader(htmlText), &out, opts); err != nil {
		return nil, err
	}
	return out.Bytes(), nil
}

const minTextArea = 1440 // never let margins squeeze the text below an inch

// defaultDistance is the distance of the header and the footer from the edge
// of the paper, half an inch.
const defaultDistance = 708

// pageOptions settles the page setup. What the caller sets in Page wins;
// what it leaves unset comes from the document's @page rules, and then from
// the defaults (A4 portrait, one inch margins).
func pageOptions(p Page, pc model.PageCSS) ooxml.Page {
	var w, h int
	switch {
	case p.Size.Width > 0 && p.Size.Height > 0:
		w, h = int(p.Size.Width), int(p.Size.Height)
	case pc.Width > 0 && pc.Height > 0:
		w, h = pc.Width, pc.Height
	default:
		w, h = int(A4.Width), int(A4.Height)
	}
	// Orientation: Landscape in Options, else the one @page asks for (by a
	// keyword or by giving the longer side first), else portrait. It applies
	// to whichever size was chosen.
	landscape := p.Landscape || pc.Orientation == "landscape"
	if landscape == (w < h) {
		w, h = h, w
	}
	m := p.Margins
	if m == (Margins{}) {
		m = Margins{Inch, Inch, Inch, Inch}
		side := func(v int, dst *Twips) {
			if v >= 0 {
				*dst = Twips(v)
			}
		}
		side(pc.Margins[model.Top], &m.Top)
		side(pc.Margins[model.Right], &m.Right)
		side(pc.Margins[model.Bottom], &m.Bottom)
		side(pc.Margins[model.Left], &m.Left)
	}
	o := ooxml.Page{
		PageWidth:    w,
		PageHeight:   h,
		Landscape:    w > h,
		MarginTop:    max(int(m.Top), 0),
		MarginRight:  max(int(m.Right), 0),
		MarginBottom: max(int(m.Bottom), 0),
		MarginLeft:   max(int(m.Left), 0),
		HeaderDist:   defaultDistance,
		FooterDist:   defaultDistance,
	}
	distances(&o, pc)
	fitText(&o)
	return o
}

// namedPage settles the setup of a named page: what its @page rules ask
// for, over the setup of the plain pages.
func namedPage(o ooxml.Page, pc model.PageCSS) ooxml.Page {
	if pc.Width > 0 && pc.Height > 0 {
		o.PageWidth, o.PageHeight = pc.Width, pc.Height
	}
	if pc.Orientation != "" && (pc.Orientation == "landscape") == (o.PageWidth < o.PageHeight) {
		o.PageWidth, o.PageHeight = o.PageHeight, o.PageWidth
	}
	o.Landscape = o.PageWidth > o.PageHeight
	for side, m := range map[int]*int{model.Top: &o.MarginTop, model.Right: &o.MarginRight, model.Bottom: &o.MarginBottom, model.Left: &o.MarginLeft} {
		if pc.Margins[side] >= 0 {
			*m = pc.Margins[side]
		}
	}
	distances(&o, pc)
	fitText(&o)
	return o
}

// distances takes the distances of the header and the footer that @page
// rules give.
func distances(o *ooxml.Page, pc model.PageCSS) {
	if pc.Header >= 0 {
		o.HeaderDist = pc.Header
	}
	if pc.Footer >= 0 {
		o.FooterDist = pc.Footer
	}
}

// fitText drops margins that leave less than minTextArea for the text.
func fitText(o *ooxml.Page) {
	if o.PageWidth-o.MarginLeft-o.MarginRight < minTextArea {
		o.MarginLeft, o.MarginRight = 0, 0
	}
	if o.PageHeight-o.MarginTop-o.MarginBottom < minTextArea {
		o.MarginTop, o.MarginBottom = 0, 0
	}
}

// textArea returns the width and height of the text on a page.
func textArea(o ooxml.Page) (int, int) {
	return o.PageWidth - o.MarginLeft - o.MarginRight, o.PageHeight - o.MarginTop - o.MarginBottom
}

// maxResourceBytes caps what DirLoader will read for one resource.
const maxResourceBytes = 64 << 20

// DirLoader returns a ResourceLoader that serves files from dir and nothing
// else. References are taken as paths relative to dir; absolute paths,
// paths that climb out of dir, symbolic links that lead outside it and
// URLs with a scheme are all refused. Use it for HTML saved on disk next to
// its images and stylesheets.
func DirLoader(dir string) ResourceLoader {
	return func(ctx context.Context, ref string) ([]byte, error) {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		u, err := url.Parse(ref)
		if err != nil {
			return nil, fmt.Errorf("invalid reference")
		}
		if u.Scheme != "" || u.Host != "" {
			return nil, fmt.Errorf("only local files are loaded")
		}
		name := filepath.FromSlash(u.Path)
		if name == "" || filepath.IsAbs(name) {
			return nil, fmt.Errorf("only paths relative to the document are loaded")
		}
		root, err := os.OpenRoot(dir)
		if err != nil {
			return nil, err
		}
		defer root.Close()
		f, err := root.Open(name)
		if err != nil {
			return nil, fmt.Errorf("cannot open file")
		}
		defer f.Close()
		data, err := io.ReadAll(io.LimitReader(f, maxResourceBytes+1))
		if err != nil {
			return nil, fmt.Errorf("cannot read file")
		}
		if len(data) > maxResourceBytes {
			return nil, fmt.Errorf("file is too large")
		}
		return data, nil
	}
}

// tocLevels returns the heading levels the table of contents lists, or 0
// for none.
func tocLevels(o Options) int {
	if !o.TOC {
		return 0
	}
	if o.TOCLevels <= 0 {
		return 3
	}
	return min(o.TOCLevels, 9)
}

// ErrReference is wrapped by the error Convert returns when
// Options.Reference is not a .docx file it can use.
var ErrReference = ooxml.ErrReference

// withReference lays a reference document's page setup over what the
// document's @page rules ask for, since the reference wins over them.
func withReference(pc model.PageCSS, ref *ooxml.Reference) model.PageCSS {
	if ref == nil {
		return pc
	}
	rp := ref.Page
	if rp.Width > 0 && rp.Height > 0 {
		pc.Width, pc.Height, pc.Orientation = rp.Width, rp.Height, "portrait"
		if rp.Landscape || rp.Width > rp.Height {
			pc.Orientation = "landscape"
		}
	}
	for side, v := range map[int]int{model.Top: rp.Top, model.Right: rp.Right, model.Bottom: rp.Bottom, model.Left: rp.Left} {
		if v >= 0 {
			pc.Margins[side] = v
		}
	}
	return pc
}
