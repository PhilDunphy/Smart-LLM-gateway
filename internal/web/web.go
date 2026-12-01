// Package web serves a tiny chat UI embedded in the binary, so anyone can
// try the gateway from a browser: no Docker, no curl, no SDK.
package web

import (
	_ "embed"
	"net/http"
)

//go:embed index.html
var page []byte

func Handler() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Header().Set("Content-Security-Policy", "default-src 'self'; style-src 'self' 'unsafe-inline'; script-src 'self' 'unsafe-inline'")
		w.Write(page)
	})
}
