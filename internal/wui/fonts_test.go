package wui

import (
	"io"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"testing/fstest"
)

// The page's typefaces come from goframework's graphics-fonts/webfonts:
// each face a WOFF2 under /fonts/, their @font-face rules at
// /fonts/fonts.css, which the page links, and the page names GoFramework
// UI first.
func TestThePagesFonts(t *testing.T) {
	server := httptest.NewUnstartedServer(nil)
	address := server.Listener.Addr().String()
	page := fstest.MapFS{"index.html": {Data: []byte("<!doctype html>")}, "app.js": {Data: []byte("export {}")}}
	web, err := New(Config{Daemon: "ws://127.0.0.1:1/clients", Page: page, Log: func(string, ...any) {}, Listen: address})
	if err != nil {
		t.Fatal(err)
	}
	server.Config.Handler = web
	server.Start()
	defer server.Close()
	var session *http.Cookie // no sessions here
	fetch := func(path string) (*http.Response, string) {
		t.Helper()
		request, _ := http.NewRequest(http.MethodGet, "http://"+address+path, nil)
		if session != nil {
			request.AddCookie(session)
		}
		response, err := http.DefaultClient.Do(request)
		if err != nil {
			t.Fatal(err)
		}
		defer response.Body.Close()
		body, _ := io.ReadAll(response.Body)
		return response, string(body)
	}
	for _, name := range []string{"GoFrameworkUI-Regular.woff2", "GoFrameworkUI-Bold.woff2", "GoFrameworkCode-Regular.woff2"} {
		response, body := fetch("/fonts/" + name)
		if response.StatusCode != http.StatusOK || response.Header.Get("Content-Type") != "font/woff2" || !strings.HasPrefix(body, "wOF2") {
			t.Errorf("/fonts/%s: %d %q", name, response.StatusCode, response.Header.Get("Content-Type"))
		}
	}
	response, css := fetch("/fonts/fonts.css")
	if response.StatusCode != http.StatusOK || !strings.HasPrefix(response.Header.Get("Content-Type"), "text/css") ||
		!strings.Contains(css, `font-family:"GoFramework UI"`) || !strings.Contains(css, `font-family:"GoFramework Code"`) {
		t.Errorf("/fonts/fonts.css: %d %q\n%s", response.StatusCode, response.Header.Get("Content-Type"), css)
	}
	var text string
	for _, name := range []string{"index.html", "app.css"} {
		data, err := fs.ReadFile(Files, name)
		if err != nil {
			t.Fatal(err)
		}
		text += string(data)
	}
	if !strings.Contains(text, `<link rel="stylesheet" href="fonts/fonts.css">`) || !strings.Contains(text, `"GoFramework UI", `) {
		t.Errorf("the page does not link fonts/fonts.css, or names GoFramework UI first nowhere")
	}
}
