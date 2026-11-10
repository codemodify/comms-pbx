package wui

import (
	"context"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"testing/fstest"
	"time"

	"goframework.io/app-spec/protocol/transport"
	plugin "goframework.io/app-spec/protocol/transport/websocket"
	httpserver "goframework.io/networking-http-server"
	ws "goframework.io/networking-websocket"
)

// The page's WebSocket goes on to pbxd with the page's Origin and its
// token: the page of this server's origin connects, and pbxd sees that
// origin; a page of another site is refused (403); a program, which sends
// no Origin, goes on as one; a token pbxd refuses is refused (401), its
// answer passed back. pbxd here is app-spec's WebSocket handler, the check
// pbxd's ws:// listener makes, given the origins pbxd lists for its "wui":
// httpserver.OriginsOf of this server's address (the rule the server keeps
// too, R38).
func TestOnlyThePagesOriginReachesTheDaemon(t *testing.T) {
	const token = "a-session-token"
	origins := make(chan string, 4)
	page := httptest.NewUnstartedServer(nil) // its address first: the server and the daemon are told it
	address := page.Listener.Addr().String()
	_, port, _ := net.SplitHostPort(address)
	own := "http://" + address
	daemon := httptest.NewServer(plugin.Handler(httpserver.OriginsOf(address), func(_ *http.Request, presented, _ string) bool {
		return presented == token
	}, func(connection net.Conn, _ *http.Request) {
		origins <- transport.OriginOf(connection)
		connection.Close()
	}))
	defer daemon.Close()
	handler, err := New(Config{
		Daemon: "ws://" + daemon.Listener.Addr().String() + "/clients",
		Page:   fstest.MapFS{"index.html": {Data: []byte("<!doctype html>")}},
		Log:    func(string, ...any) {},
		Listen: address,
	})
	if err != nil {
		t.Fatal(err)
	}
	page.Config.Handler = handler
	page.Start()
	defer page.Close()

	for _, c := range []struct {
		name, origin, token string
		want                int // 101 connected, or the refusal
	}{
		{"its own page", own, token, http.StatusSwitchingProtocols},
		{"its own page by localhost", "http://localhost:" + port, token, http.StatusSwitchingProtocols},
		{"its own page, a wrong token", own, "a-wrong-token", http.StatusUnauthorized},
		{"another site's page", "http://evil.example", token, http.StatusForbidden},
		{"another site at this port", "http://evil.example:" + port, token, http.StatusForbidden},
		{"another port's page", "http://127.0.0.1:1", token, http.StatusForbidden},
		{"a sandboxed page", "null", token, http.StatusForbidden},
		{"a program, no Origin", "", token, http.StatusSwitchingProtocols},
	} {
		header := http.Header{}
		if c.origin != "" {
			header.Set("Origin", c.origin)
		}
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		conn, err := ws.Dial(ctx, "ws://"+address+"/clients", ws.Header(header), ws.Subprotocols(plugin.Subprotocol, plugin.TokenSubprotocol(c.token)))
		cancel()
		var refusal *ws.HandshakeError
		switch {
		case err == nil:
			conn.CloseNow()
			if c.want != http.StatusSwitchingProtocols {
				t.Errorf("%s: connected, want %d", c.name, c.want)
				continue
			}
			if got := <-origins; !strings.EqualFold(got, c.origin) {
				t.Errorf("%s: the daemon saw the origin %q, want %q", c.name, got, c.origin)
			}
		case errors.As(err, &refusal):
			if refusal.Status != c.want {
				t.Errorf("%s: %d, want %d", c.name, refusal.Status, c.want)
			}
		default:
			t.Errorf("%s: %v", c.name, err)
		}
	}
}

// What the server's Origins lets through by mistake, the daemon still
// refuses: a name given in Hosts that the daemon does not list as an
// origin.
func TestTheDaemonChecksTheOriginToo(t *testing.T) {
	page := httptest.NewUnstartedServer(nil)
	address := page.Listener.Addr().String()
	_, port, _ := net.SplitHostPort(address)
	daemon := httptest.NewServer(plugin.Handler([]string{"http://" + address}, nil, func(connection net.Conn, _ *http.Request) { connection.Close() }))
	defer daemon.Close()
	handler, err := New(Config{
		Daemon: "ws://" + daemon.Listener.Addr().String() + "/clients",
		Page:   fstest.MapFS{"index.html": {Data: []byte("<!doctype html>")}},
		Log:    func(string, ...any) {},
		Listen: address,
		Hosts:  []string{"pbx.lan:" + port},
	})
	if err != nil {
		t.Fatal(err)
	}
	page.Config.Handler = handler
	page.Start()
	defer page.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	_, err = ws.Dial(ctx, "ws://"+address+"/clients", ws.Header(http.Header{"Origin": {"http://pbx.lan:" + port}}), ws.Subprotocols(plugin.Subprotocol))
	var refusal *ws.HandshakeError
	if !errors.As(err, &refusal) || refusal.Status != http.StatusForbidden {
		t.Errorf("a page of a name the daemon does not list: %v, want a 403", err)
	}
}
