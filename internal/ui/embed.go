// Package ui embeds the HTML templates and local static assets (no CDN, D3).
package ui

import (
	"embed"
	"html/template"
)

//go:embed templates static samples icons
var FS embed.FS

// Icon is one Lucide icon (icons/<name>.svg) as inline SVG. It is hidden from screen readers, so the text beside it
// must say the same.
func Icon(name string) (template.HTML, error) {
	b, err := FS.ReadFile("icons/" + name + ".svg")
	return template.HTML(b), err
}
