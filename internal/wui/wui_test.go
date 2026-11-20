package wui

import (
	"io/fs"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"testing/fstest"
)

// The server answers to its own names only, and passes on only its own
// page's WebSocket: a page of another site, open in the same browser, or
// one whose name was pointed at the server, cannot reach pbxd through it.
func TestOnlyItsOwnPage(t *testing.T) {
	handler, err := New(Config{
		Daemon: "ws://127.0.0.1:1/clients", // nothing there: a request let through is a 502
		Page:   fstest.MapFS{"index.html": {Data: []byte("<!doctype html>")}},
		Log:    func(string, ...any) {},
		Listen: "127.0.0.1:7480",
		Hosts:  []string{"pbx.example.com"},
	})
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		name, host, path, origin string
		want                     int
	}{
		{"the page", "127.0.0.1:7480", "/", "", http.StatusOK},
		{"the page by localhost", "localhost:7480", "/", "", http.StatusOK},
		{"the page by a name given", "pbx.example.com", "/", "", http.StatusOK},
		{"the page by a name given, its port written", "pbx.example.com:443", "/", "", http.StatusOK},
		{"a rebound name", "evil.example:7480", "/", "", http.StatusMisdirectedRequest},
		{"another port", "127.0.0.1:7444", "/", "", http.StatusMisdirectedRequest},
		{"a rebound name's WebSocket", "evil.example:7480", "/clients", "http://evil.example:7480", http.StatusMisdirectedRequest},
		{"another site's page", "127.0.0.1:7480", "/clients", "https://evil.example", http.StatusForbidden},
		{"another port's page", "127.0.0.1:7480", "/clients", "http://127.0.0.1:8080", http.StatusForbidden},
		{"another site's page by its own name", "127.0.0.1:7480", "/clients", "http://evil.example", http.StatusForbidden},
		{"a sandboxed page", "127.0.0.1:7480", "/clients", "null", http.StatusForbidden},
		{"its own page", "127.0.0.1:7480", "/clients", "http://127.0.0.1:7480", http.StatusBadGateway},
		{"its own page by localhost", "127.0.0.1:7480", "/clients", "http://localhost:7480", http.StatusBadGateway},
		{"its own page by a name given", "pbx.example.com", "/clients", "https://pbx.example.com", http.StatusBadGateway},
		{"a program, no Origin", "127.0.0.1:7480", "/clients", "", http.StatusBadGateway},
	} {
		request := httptest.NewRequest(http.MethodGet, "http://"+c.host+c.path, nil)
		if c.origin != "" {
			request.Header.Set("Origin", c.origin)
		}
		recorder := httptest.NewRecorder()
		handler.ServeHTTP(recorder, request)
		if recorder.Code != c.want {
			t.Errorf("%s: %d, want %d", c.name, recorder.Code, c.want)
		}
	}
}

// The page is sent with its content's ETag and revalidated each time
// (no-cache), so a browser gets a 304 while the page is the same and the
// next build's page at once, compressed when the browser takes it; every
// answer carries PagePolicy with voicemail's media-src; a name the server
// does not have is told so (R38).
func TestThePage(t *testing.T) {
	handler, err := New(Config{
		Daemon: "ws://127.0.0.1:1/clients",
		Page:   Files,
		Log:    func(string, ...any) {},
		Listen: "127.0.0.1:7480",
	})
	if err != nil {
		t.Fatal(err)
	}
	get := func(host, path, etag string, gzip bool) *httptest.ResponseRecorder {
		request := httptest.NewRequest(http.MethodGet, "http://"+host+path, nil)
		if etag != "" {
			request.Header.Set("If-None-Match", etag)
		}
		if gzip {
			request.Header.Set("Accept-Encoding", "gzip")
		}
		recorder := httptest.NewRecorder()
		handler.ServeHTTP(recorder, request)
		return recorder
	}
	if got := get("127.0.0.1:7480", "/favicon.ico", "", false); got.Code != http.StatusNoContent {
		t.Errorf("/favicon.ico: %d, want 204 (no icon, and no 404 in the console)", got.Code)
	}
	for path, kind := range map[string]string{"/": "text/html; charset=utf-8", "/app.js": "text/javascript; charset=utf-8", "/app.css": "text/css; charset=utf-8"} {
		for _, gzip := range []bool{false, true} {
			first := get("127.0.0.1:7480", path, "", gzip)
			etag := first.Header().Get("Etag")
			if first.Code != http.StatusOK || etag == "" || first.Header().Get("Cache-Control") != "no-cache" {
				t.Errorf("%s (gzip %v): %d, ETag %q, Cache-Control %q; want 200, an ETag, no-cache", path, gzip, first.Code, etag, first.Header().Get("Cache-Control"))
			}
			if got := first.Header().Get("Content-Type"); got != kind {
				t.Errorf("%s: Content-Type %q, want %q", path, got, kind)
			}
			if got := first.Header().Get("Content-Security-Policy"); got != Policy || !strings.Contains(got, "media-src 'self' blob:") {
				t.Errorf("%s: Content-Security-Policy %q, want Policy", path, got)
			}
			if again := get("127.0.0.1:7480", path, etag, gzip); again.Code != http.StatusNotModified {
				t.Errorf("%s (gzip %v) revalidated: %d, want 304", path, gzip, again.Code)
			}
		}
	}
	if got := get("127.0.0.1:7480", "/app.js", "", true); got.Header().Get("Content-Encoding") != "gzip" {
		t.Errorf("/app.js asked with gzip: Content-Encoding %q", got.Header().Get("Content-Encoding"))
	}
	for _, path := range []string{"/nothing", "/config.json"} {
		if got := get("127.0.0.1:7480", path, "", false); got.Code != http.StatusNotFound {
			t.Errorf("%s: %d, want 404", path, got.Code)
		}
	}
	if got := get("evil.example:7480", "/", "", false); got.Code != http.StatusMisdirectedRequest || strings.TrimSpace(got.Body.String()) != "Misdirected Request" {
		t.Errorf("a rebound name: %d %q, want 421 Misdirected Request", got.Code, got.Body.String())
	}
}

// The built page keeps to the policy: no inline script, its one script its
// own app.js, and no inline handler.
func TestThePageHasNoInlineScript(t *testing.T) {
	data, err := fs.ReadFile(Files, "index.html")
	if err != nil {
		t.Fatal(err)
	}
	text := strings.ToLower(string(data))
	for rest := text; ; {
		at := strings.Index(rest, "<script")
		if at < 0 {
			break
		}
		tag := rest[at : at+strings.Index(rest[at:], ">")+1]
		if !strings.Contains(tag, `src="app.js"`) || !strings.HasPrefix(rest[at+len(tag):], "</script>") {
			t.Errorf("index.html: a script the policy refuses: %s", tag)
		}
		rest = rest[at+len(tag):]
	}
	for _, handler := range []string{" onclick=", " onload=", " onerror=", " onsubmit=", " oninput=", " onchange=", "javascript:"} {
		if strings.Contains(text, handler) {
			t.Errorf("index.html: an inline handler the policy refuses: %q", handler)
		}
	}
}

// A name that is not a Host value, a server with no names, or a pbxd that
// is not a WebSocket, is an error, not a panic or a server refusing
// everything.
func TestNamesThatAreNot(t *testing.T) {
	page := fstest.MapFS{"index.html": {Data: []byte("<!doctype html>")}}
	for _, config := range []Config{
		{Listen: "127.0.0.1:7480", Hosts: []string{"https://pbx.example.com"}},
		{Listen: "192.0.2.1:443"},
		{Listen: "127.0.0.1:7480", Daemon: "unix:///run/comms-pbx/pbxd.sock"},
	} {
		if config.Daemon == "" {
			config.Daemon = "ws://127.0.0.1:1/clients"
		}
		config.Page, config.Log = page, func(string, ...any) {}
		if _, err := New(config); err == nil {
			t.Errorf("listen %q, hosts %q, daemon %q: no error", config.Listen, config.Hosts, config.Daemon)
		}
	}
	if _, err := New(Config{Daemon: "ws://127.0.0.1:1/clients", Page: page, Log: func(string, ...any) {}, Listen: "192.0.2.1:443", Hosts: []string{"pbx.example.com"}}); err != nil {
		t.Errorf("off the loopback interface with a name: %v", err)
	}
}
