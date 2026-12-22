// Package static holds the explorer page.
package static

import "embed"

// Files is the page and its assets.
//
//go:embed index.html app.js app.css lanes.js motorsound.js
var Files embed.FS
