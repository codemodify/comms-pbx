// Package wui serves comms-pbx's web UI from pbxd (design D9): the page
// built from wui/web into frontend/ (wui/web/build.sh), and config.json
// telling the page where pbxd's clients connect.
//
// The page and pbxd's clients are on two listeners until clienthost can
// be mounted on an application's own HTTP server (comms-chat-team's
// goframework gap #7); pbxd lists the page's origin among the clients'
// Origins itself.
package wui

import (
	"embed"
	"encoding/json"
	"io/fs"
	"net/http"
	"net/url"
	"strings"

	httpserver "goframework.io/networking-http-server"
)

//go:embed frontend
var frontend embed.FS

// Handler serves the page; clients is the URL the page connects to,
// "wss://pbx.example.com:7444/clients".
func Handler(clients string) (http.Handler, error) {
	files, err := fs.Sub(frontend, "frontend")
	if err != nil {
		return nil, err
	}
	target, err := url.Parse(clients)
	if err != nil {
		return nil, err
	}
	configuration, _ := json.Marshal(map[string]string{"clients": clients})
	// the page runs only its own script and talks only to pbxd; it plays
	// voicemail from blob: URLs it makes of what pbxd sends
	policy := "default-src 'self'; script-src 'self'; style-src 'self'; img-src 'self' data:; media-src blob:; " +
		"connect-src 'self' " + target.Scheme + "://" + target.Host + "; frame-ancestors 'none'; base-uri 'none'; form-action 'self'"
	secure := func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			header := w.Header()
			header.Set("Content-Security-Policy", policy)
			header.Set("X-Content-Type-Options", "nosniff")
			header.Set("Referrer-Policy", "no-referrer")
			header.Set("X-Frame-Options", "DENY")
			if r.URL.Path == "/" || strings.HasSuffix(r.URL.Path, ".json") || strings.HasSuffix(r.URL.Path, ".html") {
				header.Set("Cache-Control", "no-cache")
			}
			next.ServeHTTP(w, r)
		})
	}
	mux := httpserver.NewMux(httpserver.Recover(nil), secure, httpserver.Gzip(httpserver.Compression{}))
	mux.HandleFunc("GET /config.json", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.Write(configuration)
	})
	mux.Handle("GET /", http.FileServerFS(files))
	return mux, nil
}

// Origins are the origins a browser gives for a page at page: its own, and
// its twin under localhost or 127.0.0.1.
func Origins(page string) ([]string, error) {
	u, err := url.Parse(page)
	if err != nil {
		return nil, err
	}
	origins := []string{u.Scheme + "://" + u.Host}
	host, port := u.Hostname(), u.Port()
	if port != "" {
		port = ":" + port
	}
	switch host {
	case "127.0.0.1":
		origins = append(origins, u.Scheme+"://localhost"+port)
	case "localhost":
		origins = append(origins, u.Scheme+"://127.0.0.1"+port)
	}
	return origins, nil
}
