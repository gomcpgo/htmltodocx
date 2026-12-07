package main

import (
	"archive/zip"
	"bytes"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestRun(t *testing.T) {
	dir := t.TempDir()
	in := filepath.Join(dir, "page.html")
	if err := os.WriteFile(in, []byte(`<h1>Hi</h1><img src="missing.png" alt="m">`), 0o644); err != nil {
		t.Fatal(err)
	}

	// Default output name, flags after the input file, warnings on stderr.
	var stderr bytes.Buffer
	if err := run([]string{in, "-page", "letter", "-landscape"}, nil, nil, &stderr); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(filepath.Join(dir, "page.docx"))
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.HasPrefix(data, []byte("PK")) {
		t.Error("output is not a zip file")
	}
	if !strings.Contains(stderr.String(), "warning: image:") {
		t.Errorf("expected an image warning, got %q", stderr.String())
	}

	// Standard input to standard output, quietly.
	var stdout bytes.Buffer
	stderr.Reset()
	if err := run([]string{"-q", "-"}, strings.NewReader("<p>x</p>"), &stdout, &stderr); err != nil {
		t.Fatal(err)
	}
	if !bytes.HasPrefix(stdout.Bytes(), []byte("PK")) || stderr.Len() != 0 {
		t.Errorf("stdout %d bytes, stderr %q", stdout.Len(), stderr.String())
	}

	for _, args := range [][]string{{}, {in, in}, {in, "-page", "b5"}, {in, "-css", "some"}, {filepath.Join(dir, "nope.html")}} {
		if err := run(args, nil, &stdout, &stderr); err == nil {
			t.Errorf("run(%v) should fail", args)
		}
	}
	if entries, _ := os.ReadDir(dir); len(entries) != 2 {
		t.Errorf("expected only the input and output in %s, found %d entries", dir, len(entries))
	}
}

// documentXML converts html with args and returns word/document.xml.
func documentXML(t *testing.T, html string, args ...string) string {
	t.Helper()
	var stdout, stderr bytes.Buffer
	if err := run(append(args, "-q", "-"), strings.NewReader(html), &stdout, &stderr); err != nil {
		t.Fatal(err)
	}
	zr, err := zip.NewReader(bytes.NewReader(stdout.Bytes()), int64(stdout.Len()))
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range zr.File {
		if f.Name == "word/document.xml" {
			rc, err := f.Open()
			if err != nil {
				t.Fatal(err)
			}
			defer rc.Close()
			data, err := io.ReadAll(rc)
			if err != nil {
				t.Fatal(err)
			}
			return string(data)
		}
	}
	t.Fatal("no word/document.xml")
	return ""
}

// Page flags apply only when given, so a document's @page is not overridden
// by their defaults.
func TestPageFlagsOnlyWhenGiven(t *testing.T) {
	const html = `<style>@page { size: letter landscape; margin: 0.5in }</style><p>x</p>`
	doc := documentXML(t, html)
	if !strings.Contains(doc, `<w:pgSz w:w="15840" w:h="12240" w:orient="landscape"/><w:pgMar w:top="720" w:right="720" w:bottom="720" w:left="720"`) {
		t.Errorf("without flags the @page rule should apply: %s", doc[strings.Index(doc, "<w:sectPr>"):])
	}
	doc = documentXML(t, html, "-page", "a4", "-margin", "10")
	if !strings.Contains(doc, `<w:pgSz w:w="16838" w:h="11906" w:orient="landscape"/><w:pgMar w:top="567"`) {
		t.Errorf("flags should win over @page: %s", doc[strings.Index(doc, "<w:sectPr>"):])
	}
}
