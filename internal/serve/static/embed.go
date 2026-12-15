// Package static holds the unchanged version 1 explorer page.
package static

import "embed"

// Files is the page and its two assets.
//
//go:embed index.html app.js app.css
var Files embed.FS
