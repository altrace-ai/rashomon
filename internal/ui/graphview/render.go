package graphview

import (
	_ "embed"

	"github.com/altrace-ai/rashomon/v2/internal/ui/pagetext"
)

//go:embed assets/graph.html
var page string

// Render is the page for v: one file with no outside reference.
func Render(v View) ([]byte, error) { return pagetext.Fill(page, v) }
