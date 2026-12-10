package management

import (
	"embed"
	"net/http"
)

//go:embed web/index.html web/app.js web/style.css
var pageFiles embed.FS

func servePage(w http.ResponseWriter, r *http.Request) bool {
	name, contentType := "", ""
	switch r.URL.Path {
	case "/":
		name, contentType = "web/index.html", "text/html; charset=utf-8"
	case "/app.js":
		name, contentType = "web/app.js", "text/javascript; charset=utf-8"
	case "/style.css":
		name, contentType = "web/style.css", "text/css; charset=utf-8"
	default:
		return false
	}
	data, err := pageFiles.ReadFile(name)
	if err != nil {
		http.Error(w, "management page unavailable", 500)
		return true
	}
	w.Header().Set("Content-Type", contentType)
	_, _ = w.Write(data)
	return true
}
