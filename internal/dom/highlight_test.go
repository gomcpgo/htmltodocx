package dom

import (
	"testing"

	"github.com/gomcpgo/htmltodocx/internal/css"
)

// Every palette colour must stay readable on the code block's grey.
func TestTokenColorsContrast(t *testing.T) {
	grey, _ := css.HexColor("F5F5F5")
	for k, hex := range tokenColors {
		if hex == "" {
			continue
		}
		col, ok := css.HexColor(hex)
		if !ok {
			t.Fatalf("bad colour %q", hex)
		}
		if r := col.Contrast(grey); r < 4.5 {
			t.Errorf("token kind %d: %s has contrast %.2f on F5F5F5", k, hex, r)
		}
	}
}
