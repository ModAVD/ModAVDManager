package uiwindow

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// The window shows its ground for a moment before the page is there: the page's own (--desk), light and dark.
func TestBackgroundIsThePagesGround(t *testing.T) {
	b, err := os.ReadFile(filepath.Join("..", "ui", "web", "tokens.css"))
	if err != nil {
		t.Fatal(err)
	}
	css := string(b)
	for theme, selector := range map[string]string{"light": ":root {", "dark": `:root[data-theme="dark"] {`} {
		at := strings.Index(css, selector)
		if at < 0 {
			t.Fatalf("no %s in tokens.css", selector)
		}
		c := background(theme)
		want := fmt.Sprintf("--desk: #%02X%02X%02X;", c.Red, c.Green, c.Blue)
		if body := css[at : at+strings.Index(css[at:], "}")]; !strings.Contains(body, want) {
			t.Errorf("%s: the window opens in %s, tokens.css has another --desk", theme, want)
		}
	}
}
