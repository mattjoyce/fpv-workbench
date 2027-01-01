// Package static holds the explorer page.
package static

import "embed"

// Files is the page and its assets.
//
//go:embed index.html app.js app.css lanes.js motorsound.js zoomsound.js tiles.js flighttime.js studio.js studio.css
var Files embed.FS
