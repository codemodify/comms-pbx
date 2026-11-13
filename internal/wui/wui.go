// Package wui is pbx-wui's HTTP side (design D9; ledger R30, R38): it
// serves comms-pbx's web UI, the page built from wui/web into frontend/
// (wui/web/build.sh), and passes the page's WebSocket, at /clients beside
// it (one origin, one port), on to one of pbxd's ws:// or wss:// clients'
// listeners, as office-calculator-wui and commander-wui do. pbxd keeps its
// clients' listeners and SIP only.
//
// It answers only to its own names (Config.Listen's and Config.Hosts): a
// page of another site whose name was pointed at the server (DNS
// rebinding) is refused, 421 (httpserver.Hosts); and it passes on only its
// own page's WebSocket: one opened by a page of any other origin is
// refused, 403 (httpserver.Origins, given httpserver.OriginsOf of the same
// names). The page's Origin goes on to pbxd, which checks it again against
// the origins it lists (pbxd.json's origins, and OriginsOf of its "wui"
// object's listen and hosts: the same names). Clients coming through still
// sign in, as at any of pbxd's network listeners. pbxd is told each
// browser's address (httpserver.Forward: the Forwarded header, whatever
// the browser sent replaced), which it takes from pbx-wui alone, so that
// it throttles sign-ins by address as well as by login (R47).
package wui

import (
	"embed"
	"fmt"
	"io/fs"
	"net/http"
	"net/http/httputil"
	"net/url"

	"goframework.io/graphics-fonts/webfonts"
	httpserver "goframework.io/networking-http-server"
)

//go:embed frontend
var embedded embed.FS

// Files are the page's files: index.html, app.css, app.js and its map.
var Files, _ = fs.Sub(embedded, "frontend")

// Policy is the page's Content-Security-Policy: PagePolicy, and voicemail
// played from the blob: URLs the page makes of what pbxd sends, the
// directive PagePolicy lacks, added as networking-http-server's readme
// says.
const Policy = httpserver.PagePolicy + "; media-src 'self' blob:"

// Config is what the server needs.
type Config struct {
	// Daemon is pbxd's clients' WebSocket: "ws://127.0.0.1:7444/clients".
	Daemon string
	// Page is the page's files (Files).
	Page fs.FS
	// Log hears what goes wrong.
	Log func(format string, v ...any)
	// Listen is where the server is reached, "127.0.0.1:7480": on the
	// loopback interface, its names are localhost, 127.0.0.1 and [::1] at
	// that port (httpserver.LoopbackNames).
	Listen string
	// Hosts are more names it answers to ("pbx.example.com"), for a server
	// reached over the network, through a proxy, or by another name.
	Hosts []string
}

// New returns the server's handler. A name in Hosts that is not a Host
// value (host[:port]) is an error, and so is a server with no names: one
// listening off the loopback interface with no Hosts.
func New(config Config) (handler http.Handler, err error) {
	target, err := url.Parse(config.Daemon)
	if err != nil || (target.Scheme != "ws" && target.Scheme != "wss") || target.Host == "" {
		return nil, fmt.Errorf("pbxd's address %q is not a ws:// or wss:// URL", config.Daemon)
	}
	if _, err := fs.Stat(config.Page, "index.html"); err != nil {
		return nil, err
	}
	// app.js and app.css keep their names from build to build: none is
	// hashed, each is revalidated
	page, err := httpserver.Page(config.Page, httpserver.PageSettings{})
	if err != nil {
		return nil, err
	}
	defer func() { // Hosts and OriginsOf panic on a name that is not a Host value
		if problem := recover(); problem != nil {
			handler, err = nil, fmt.Errorf("the web UI's names (listen %q, hosts %q): %v", config.Listen, config.Hosts, problem)
		}
	}()
	names := append(httpserver.LoopbackNames(config.Listen), config.Hosts...)
	if len(names) == 0 { // Hosts would refuse every request
		return nil, fmt.Errorf("the web UI's address %q is not on the loopback interface: give the names it is reached by in hosts", config.Listen)
	}
	mux := httpserver.NewMux(httpserver.Hosts(names...), httpserver.SecurityHeaders(Policy), httpserver.Recover(nil))
	mux.Handle("GET /", httpserver.Gzip(httpserver.Compression{})(page))
	// the page's typefaces, GoFramework UI and Code (goframework's
	// graphics-fonts/webfonts): each face's WOFF2 under /fonts/, and
	// /fonts/fonts.css, their @font-face rules, which the page links
	faces := webfonts.Default()
	mux.Handle("GET /fonts/", http.StripPrefix("/fonts/", webfonts.Handler(faces)))
	fontsCSS := []byte(webfonts.CSS("/fonts/", faces))
	mux.HandleFunc("GET /fonts/fonts.css", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/css; charset=utf-8")
		w.Header().Set("Cache-Control", "no-cache")
		w.Write(fontsCSS)
	})
	mux.Handle("GET /clients", httpserver.Origins(httpserver.OriginsOf(config.Listen, config.Hosts...)...)(proxy(target, config.Log)))
	return mux, nil
}

// proxy passes the page's WebSocket on to pbxd with the page's Origin as
// the browser sent it, so that pbxd's own check (its Origins) refuses what
// Origins let through by mistake, 403, which comes back to the browser as
// it is; and with the browser's address in Forwarded, browsers coming to
// pbx-wui directly (none trusted in front of it).
func proxy(target *url.URL, log func(string, ...any)) http.Handler {
	upstream := *target
	upstream.Scheme = map[string]string{"ws": "http", "wss": "https"}[target.Scheme]
	forward := httpserver.Forward(httpserver.Proxies{})
	return &httputil.ReverseProxy{
		Rewrite: func(request *httputil.ProxyRequest) {
			request.Out.URL.Scheme, request.Out.URL.Host, request.Out.URL.Path = upstream.Scheme, upstream.Host, upstream.Path
			request.Out.URL.RawPath = ""
			request.Out.Host = upstream.Host
			forward(request.Out, request.In)
		},
		FlushInterval: -1,
		ErrorHandler: func(w http.ResponseWriter, _ *http.Request, err error) {
			log("passing a page's connection on to pbxd: %v", err)
			http.Error(w, "pbxd cannot be reached", http.StatusBadGateway)
		},
	}
}
