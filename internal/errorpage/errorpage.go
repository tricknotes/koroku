// Package errorpage renders the pages that answer for an app that cannot
// answer itself (ARCHITECTURE 8.5).
package errorpage

import (
	"html"
	"strconv"
	"strings"
)

// Page is one page and its counterpart for clients that are not browsers.
type Page struct {
	Title   string
	Message string
	// Refresh makes the browser load the page again after this many
	// seconds. Zero means never.
	Refresh int
	// Text is the one-line answer for clients that do not accept HTML.
	Text string
}

var (
	// Stopped is for apps that are stopped or were never deployed.
	Stopped = Page{
		Title:   "停止中",
		Message: "このアプリは停止中です。しばらくしてから、もう一度アクセスしてください。",
		Text:    "the app is stopped",
	}
	// NotResponding is for apps that should run but cannot be reached.
	NotResponding = Page{
		Title:   "応答していません",
		Message: "このアプリは現在応答していません。しばらくしてから、もう一度アクセスしてください。",
		Text:    "the app is not responding",
	}
)

// css needs no outside resources: while the app is down, nothing under its
// hostname can be loaded.
const css = `:root { color-scheme: light dark; }
body { margin: 0; min-height: 100vh; display: grid; place-items: center; font-family: system-ui, sans-serif; line-height: 1.7; color: #1f2933; background: #f7f8fa; }
main { box-sizing: border-box; width: 100%; max-width: 34rem; padding: 2rem 1.5rem; }
h1 { margin: 0 0 .75rem; font-size: 1.375rem; line-height: 1.4; }
p { margin: 0; color: #52606d; }
@media (prefers-color-scheme: dark) { body { color: #e4e7eb; background: #14181d; } p { color: #a9b4c0; } }`

// HTML renders the page without scripts or outside resources.
func (p Page) HTML() string {
	title := html.EscapeString(p.Title)
	refresh := ""
	if p.Refresh > 0 {
		refresh = `<meta http-equiv="refresh" content="` + strconv.Itoa(p.Refresh) + `">` + "\n"
	}
	return `<!doctype html>
<html lang="ja">
<head>
<meta charset="utf-8">
<meta name="viewport" content="width=device-width, initial-scale=1">
<meta name="robots" content="noindex">
` + refresh + `<title>` + title + `</title>
<style>
` + css + `
</style>
</head>
<body>
<main>
<h1>` + title + `</h1>
<p>` + html.EscapeString(p.Message) + `</p>
</main>
</body>
</html>
`
}

// AcceptsHTML reports whether the Accept header value asks for HTML, as
// browsers do when they open a page or send a form. The Caddy configuration
// makes the same distinction (internal/caddy).
func AcceptsHTML(accept string) bool {
	return strings.Contains(accept, "text/html")
}
