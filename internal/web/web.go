// Package web embeds the admin UI.
package web

import "embed"

// Static holds index.html, app.js and style.css.
//
//go:embed static
var Static embed.FS
