package api

import (
	_ "embed"
	"net/http"

	zh "github.com/alexferl/zerohttp"
)

//go:embed index.html
var indexHTML string

//go:embed app.css
var appCSS []byte

//go:embed app.js
var appJS []byte

func serveIndex(w http.ResponseWriter, _ *http.Request) error {
	return zh.Render.HTML(w, http.StatusOK, indexHTML)
}

func serveCSS(w http.ResponseWriter, _ *http.Request) error {
	w.Header().Set("Content-Type", "text/css; charset=utf-8")
	_, err := w.Write(appCSS)
	return err
}

func serveJS(w http.ResponseWriter, _ *http.Request) error {
	w.Header().Set("Content-Type", "text/javascript; charset=utf-8")
	_, err := w.Write(appJS)
	return err
}
