package wui

import (
	"encoding/json"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strings"
	"testing"
	"testing/fstest"
)

// signInServer is a server in front of a daemon that records the headers
// of what reaches it, with sign-in on or off.
func signInServer(t *testing.T, signIn bool) (*Server, chan http.Header) {
	t.Helper()
	seen := make(chan http.Header, 8)
	daemon := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seen <- r.Header.Clone()
		w.Write([]byte("pbxd"))
	}))
	t.Cleanup(daemon.Close)
	web, err := New(Config{
		Daemon: "ws://" + daemon.Listener.Addr().String() + "/clients",
		Page:   fstest.MapFS{"index.html": {Data: []byte("<!doctype html>")}, "app.js": {Data: []byte("export {}")}},
		Log:    func(string, ...any) {},
		Listen: "127.0.0.1:7480",
		SignIn: signIn,
		Key:    []byte("0123456789abcdef0123456789abcdef"),
	})
	if err != nil {
		t.Fatal(err)
	}
	return web, seen
}

// serve serves a request of web with origin ("" none) and a cookie (nil
// none).
func serve(web http.Handler, method, target, origin string, cookie *http.Cookie) *httptest.ResponseRecorder {
	request := httptest.NewRequest(method, target, nil)
	if origin != "" {
		request.Header.Set("Origin", origin)
	}
	if cookie != nil {
		request.AddCookie(cookie)
	}
	recorder := httptest.NewRecorder()
	web.ServeHTTP(recorder, request)
	return recorder
}

// signInState is what GET /sign-in says: its status and on.
func signInState(t *testing.T, web http.Handler, cookie *http.Cookie) (int, bool) {
	t.Helper()
	recorder := serve(web, http.MethodGet, "http://127.0.0.1:7480/sign-in", "", cookie)
	var state struct {
		On bool `json:"on"`
	}
	if recorder.Code == http.StatusOK {
		if err := json.Unmarshal(recorder.Body.Bytes(), &state); err != nil || recorder.Header().Get("Cache-Control") != "no-store" {
			t.Fatalf("GET /sign-in: %q %v", recorder.Body, err)
		}
	}
	return recorder.Code, state.On
}

// Sign-in off, the default (the owner, 2026-11-14): as before it, every
// path is served with no session and no cookie set, the page's WebSocket
// goes on to pbxd with whatever the browser sent; GET /sign-in says off;
// a link is the plain address; POST /logout answers and ends nothing.
// Hosts and Origins hold either way.
func TestSignInOff(t *testing.T) {
	web, seen := signInServer(t, false)
	for _, path := range []string{"/", "/app.js", "/fonts/fonts.css"} {
		if recorder := serve(web, http.MethodGet, "http://127.0.0.1:7480"+path, "", nil); recorder.Code != http.StatusOK || len(recorder.Result().Cookies()) != 0 {
			t.Errorf("%s with sign-in off: %d", path, recorder.Code)
		}
	}
	if code, on := signInState(t, web, nil); code != http.StatusOK || on {
		t.Errorf("GET /sign-in with sign-in off: %d, on %v", code, on)
	}
	if link, err := web.Link("http://127.0.0.1:7480/"); err != nil || link != "http://127.0.0.1:7480/" {
		t.Errorf("the link with sign-in off: %q %v", link, err)
	}
	if got := serve(web, http.MethodGet, "http://evil.example:7480/", "", nil).Code; got != http.StatusMisdirectedRequest {
		t.Errorf("a rebound name with sign-in off: %d", got)
	}
	if got := serve(web, http.MethodGet, "http://127.0.0.1:7480/clients", "http://evil.example", nil).Code; got != http.StatusForbidden || len(seen) != 0 {
		t.Errorf("another site's page with sign-in off: %d, pbxd reached %d times", got, len(seen))
	}
	cookie := &http.Cookie{Name: "other", Value: "kept"}
	if got := serve(web, http.MethodGet, "http://127.0.0.1:7480/clients", "http://127.0.0.1:7480", cookie).Code; got != http.StatusOK {
		t.Fatalf("its own page's connection with sign-in off: %d", got)
	}
	if header := <-seen; header.Get("Cookie") != "other=kept" {
		t.Errorf("pbxd saw Cookie %q with sign-in off, want what the browser sent, as before", header.Get("Cookie"))
	}
	if got := serve(web, http.MethodPost, "http://127.0.0.1:7480/logout", "http://127.0.0.1:7480", nil).Code; got != http.StatusSeeOther {
		t.Errorf("logout with sign-in off: %d", got)
	}
	if got := serve(web, http.MethodGet, "http://127.0.0.1:7480/", "", nil).Code; got != http.StatusOK {
		t.Errorf("the page after a logout with sign-in off: %d", got)
	}
}

// Sign-in on: every path is 401 without a session and pbxd hears
// nothing; a link is good once, for a cookie named after the port,
// HttpOnly and SameSite=Strict; with it the page is served, /sign-in says
// on, and the page's WebSocket goes on to pbxd without the cookie; another
// site's page and its logout are refused; logout ends the session.
func TestSignInOn(t *testing.T) {
	web, seen := signInServer(t, true)
	for _, path := range []string{"/", "/app.js", "/fonts/fonts.css", "/sign-in", "/clients"} {
		if got := serve(web, http.MethodGet, "http://127.0.0.1:7480"+path, "http://127.0.0.1:7480", nil).Code; got != http.StatusUnauthorized {
			t.Errorf("%s without a session: %d, want 401", path, got)
		}
	}
	if len(seen) != 0 {
		t.Errorf("pbxd reached without a session")
	}
	if got := serve(web, http.MethodGet, "http://evil.example:7480/", "", nil).Code; got != http.StatusMisdirectedRequest {
		t.Errorf("a rebound name with sign-in on: %d", got)
	}
	link, err := web.Link("http://127.0.0.1:7480/")
	if err != nil || !strings.Contains(link, "?launch=") {
		t.Fatalf("the link: %q %v", link, err)
	}
	first := serve(web, http.MethodGet, link, "", nil)
	var session *http.Cookie
	for _, cookie := range first.Result().Cookies() {
		session = cookie
	}
	if first.Code != http.StatusOK || session == nil || session.Name != "pbx-wui-7480" || !session.HttpOnly || session.SameSite != http.SameSiteStrictMode {
		t.Fatalf("the link: %d %+v", first.Code, session)
	}
	if got := serve(web, http.MethodGet, link, "", nil).Code; got != http.StatusUnauthorized {
		t.Errorf("the link again: %d", got)
	}
	if got := serve(web, http.MethodGet, "http://127.0.0.1:7480/", "", session).Code; got != http.StatusOK {
		t.Errorf("the page with the session: %d", got)
	}
	if code, on := signInState(t, web, session); code != http.StatusOK || !on {
		t.Errorf("GET /sign-in with the session: %d, on %v", code, on)
	}
	if got := serve(web, http.MethodGet, "http://127.0.0.1:7480/clients", "http://evil.example", session).Code; got != http.StatusForbidden || len(seen) != 0 {
		t.Errorf("another site's page with the session: %d", got)
	}
	if got := serve(web, http.MethodGet, "http://127.0.0.1:7480/clients", "http://127.0.0.1:7480", session).Code; got != http.StatusOK {
		t.Fatalf("its own page's connection with the session: %d", got)
	}
	if header := <-seen; header.Get("Cookie") != "" {
		t.Errorf("pbxd saw the session cookie: %q", header.Get("Cookie"))
	}
	if got := serve(web, http.MethodPost, "http://127.0.0.1:7480/logout", "http://evil.example", session).Code; got != http.StatusForbidden {
		t.Errorf("another site's logout: %d", got)
	}
	if got := serve(web, http.MethodPost, "http://127.0.0.1:7480/logout", "http://127.0.0.1:7480", session).Code; got != http.StatusSeeOther {
		t.Errorf("logout: %d", got)
	}
	for _, path := range []string{"/", "/clients"} {
		if got := serve(web, http.MethodGet, "http://127.0.0.1:7480"+path, "http://127.0.0.1:7480", session).Code; got != http.StatusUnauthorized {
			t.Errorf("%s after logout: %d, want 401 (the page's sign of a session ended)", path, got)
		}
	}
}

// The real page: no button ending pbx-wui's session (the owner,
// 2026-11-14, in either mode), pbxd's own Sign out as before; the notice
// of a session ended, hidden, naming `pbx-wui open`; the bundle asks
// /sign-in, never POSTs /logout, and its end of the session does nothing
// with sign-in off.
func TestThePagesSession(t *testing.T) {
	index, err := fs.ReadFile(Files, "index.html")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		`<button type="button" id="signout" hidden>Sign out</button>`,
		`<section class="card" id="session-ended" role="alert" hidden>`,
		`<p>This page's session has ended. To open a new one, run <code>pbx-wui open</code> in a terminal.</p>`,
	} {
		if !strings.Contains(string(index), want) {
			t.Errorf("index.html has no %s", want)
		}
	}
	script, err := fs.ReadFile(Files, "app.js")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{`"/sign-in"`, `.on===!0`, `"session-ended"`, `"opaqueredirect"`} {
		if !strings.Contains(string(script), want) {
			t.Errorf("app.js has no %s", want)
		}
	}
	if strings.Contains(string(index), `id="sign-out"`) || strings.Contains(string(index), "End session") {
		t.Error("index.html still has End session")
	}
	for _, gone := range []string{`"/logout"`, `"sign-out"`} {
		if strings.Contains(string(script), gone) {
			t.Errorf("app.js still has %s", gone)
		}
	}
	if !endsOnlySignedIn.Match(script) {
		t.Errorf("app.js's end of the session is not held back with sign-in off")
	}
}

// endsOnlySignedIn is the page's end of the session in the minified app.js:
// nothing done when it has ended already or sign-in is off.
var endsOnlySignedIn = regexp.MustCompile(`function \w+\(\)\{\w+\|\|!\w+\|\|\(\w+=!0,\w+\.abort\(\)`)
