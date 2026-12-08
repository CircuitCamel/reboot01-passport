// Package web holds the HTML templates and static files (CSS, JS, fonts,
// images). They are embedded, so the binary is all a deployment needs.
package web

import "embed"

//go:embed templates static
var Files embed.FS
