// Command pbx-wui is comms-pbx's web UI (design D9): it serves the page,
// which shows the PBX pbxd keeps in a browser (as the terminal and desktop
// UIs show it), and passes the page's WebSocket on to pbxd, where the page
// signs in as at any of pbxd's network listeners.
//
// pbx-wui.json in comms-pbx's config folder (the machine's service folders
// as root, the user's otherwise, as pbxd's) configures it (Config), the
// environment's PBX_WUI_* override that. pbxd.json names the same address
// and names in its "wui" object, which its default origins are made of.
//
// pbx-wui's own sign-in, the launch link, is off by default (the owner,
// 2026-11-14): whoever reaches the page gets pbxd's sign-in form, as
// before. With "signIn": true in pbx-wui.json (PBX_WUI_SIGNIN=true), or
// --sign-in on the command line, the page is also for the person given
// its link: a launch link, good once, for ten minutes, which the browser
// exchanges for a session (goframework.io/networking-http-server's
// Launch), ended after 12 hours unused or 7 days at most (no button ends
// it, the owner 2026-11-14). pbx-wui prints one at start when
// its output is a terminal; while it runs,
//
//	pbx-wui link   prints a new one (the page's address with sign-in off)
//	pbx-wui open   opens a new one in the default browser
//
// (give them --sign-in too when the server was given it; the links are
// signed with the key in pbx-wui.key, in comms-pbx's runtime folder, which
// only its user may read).
package main

import (
	"context"
	"crypto/tls"
	"fmt"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/codemodify/comms-pbx/internal/wui"
	app "goframework.io/app-as-service"
	"goframework.io/app-spec/protocol"
	"goframework.io/app-spec/protocol/transport"
	config "goframework.io/config-json"
	source "goframework.io/config-source-file"
	logconfig "goframework.io/logging-config"
	connections "goframework.io/networking-connections"
	httpserver "goframework.io/networking-http-server"
	open "goframework.io/system-open"
	disk "goframework.io/vfs-source-disk"
)

// KeyFile holds the key the launch links are signed with, in the runtime
// folder.
const KeyFile = "pbx-wui.key"

// SignInFlag is the command line's switch turning sign-in on.
const SignInFlag = "--sign-in"

// Version is pbx-wui's version.
const Version = "0.1.0"

// Config is pbx-wui.json.
type Config struct {
	// Listen is where the page is served: "127.0.0.1:7480" by default;
	// ":443" (with TLS) for browsers on other machines.
	Listen string `json:"listen,omitempty"`
	// Daemon is the pbxd clients' listener the page's WebSocket goes on to,
	// one of pbxd.json's listen: "ws://127.0.0.1:7444/clients" by default.
	Daemon string `json:"daemon,omitempty"`
	// Hosts are more names the page is reached by ("pbx.example.com"),
	// beyond Listen's and, on the loopback interface, localhost's: any
	// other is refused, as a site pointed at the server would be. A web UI
	// listening off the loopback interface must give them.
	Hosts []string `json:"hosts,omitempty"`
	// TLS are the certificate and key the page is served with over https;
	// over http without them.
	TLS protocol.TLSFiles `json:"tls,omitempty"`
	// SignIn turns on pbx-wui's launch-link sign-in (--sign-in does too):
	// off by default, whoever reaches the page gets pbxd's sign-in form;
	// on, only the person given a link, before that. Turn it on where the
	// machine's other accounts (or, served to the network, other people)
	// should not reach pbxd's sign-in at all.
	SignIn bool `json:"signIn,omitempty"`
}

// signInFlag returns args without SignInFlag, and whether it was there.
func signInFlag(args []string) ([]string, bool) {
	rest, found := make([]string, 0, len(args)), false
	for _, arg := range args {
		if arg == SignInFlag {
			found = true
			continue
		}
		rest = append(rest, arg)
	}
	return rest, found
}

func main() {
	args, signIn := signInFlag(os.Args[1:])
	places, err := places()
	if err != nil {
		fail(err)
	}
	settings := Config{Listen: "127.0.0.1:7480", Daemon: "ws://127.0.0.1:7444/clients"} // the defaults
	if _, err := config.Load(&settings,
		source.Open(filepath.Join(places.Config, "pbx-wui.json")),
		source.Environment("PBX_WUI"),
	); err != nil {
		fail(err)
	}
	settings.SignIn = settings.SignIn || signIn
	if len(args) == 1 && (args[0] == "link" || args[0] == "open") {
		if err := giveLink(args[0], places, settings); err != nil {
			fail(err)
		}
		return
	}

	var listener net.Listener
	var web *httpserver.Server
	app.Run(app.App[Config]{
		Name:    "pbx-wui",
		Version: Version,
		Config:  settings,
		Logging: logconfig.Config{Level: logconfig.Info},
		Start: func(ctx context.Context, a *app.Context[Config]) error {
			settings := a.Config()
			var key []byte // made only with sign-in on
			if settings.SignIn {
				made, err := launchKey(places)
				if err != nil {
					return err
				}
				key = made
			}
			handler, err := wui.New(wui.Config{Daemon: settings.Daemon, Page: wui.Files, Log: a.Log.Warningf, Listen: settings.Listen, Hosts: settings.Hosts,
				SignIn: settings.SignIn, Key: key})
			if err != nil {
				return err
			}
			scheme := "http"
			var tlsConfig *tls.Config
			if settings.TLS.Certificate != "" || settings.TLS.Key != "" {
				if tlsConfig, err = (connections.TLSFiles{Certificate: settings.TLS.Certificate, Key: settings.TLS.Key}).Config(); err != nil {
					return fmt.Errorf("tls: %w", err)
				}
				scheme = "https"
			}
			if listener, err = net.Listen("tcp", settings.Listen); err != nil {
				return err
			}
			if tlsConfig != nil {
				listener = tls.NewListener(listener, tlsConfig)
			}
			web = &httpserver.Server{HTTP: &http.Server{Handler: handler, ReadHeaderTimeout: 10 * time.Second}}
			a.Log.Infof("pbx-wui %s: serving the page at %s://%s/, pbxd at %s", Version, scheme, listener.Addr(), settings.Daemon)
			// the link is printed where only the person sees it: a terminal,
			// not a log or a service's journal
			if info, err := os.Stdout.Stat(); settings.SignIn && err == nil && info.Mode()&os.ModeCharDevice != 0 {
				link, err := handler.Link(pageAddress(scheme, listener.Addr().String()))
				if err != nil {
					return err
				}
				fmt.Printf("pbx-wui: open %s (good once, for ten minutes; pbx-wui link gives another)\n", link)
			} else if settings.SignIn {
				a.Log.Infof("for the page's link, run pbx-wui link (or pbx-wui open)")
			}
			return nil
		},
		Run: func(ctx context.Context, a *app.Context[Config]) error {
			return web.Serve(listener) // nil once Stop began
		},
		Stop: func(ctx context.Context, a *app.Context[Config]) error {
			return web.Shutdown(ctx)
		},
	})
}

// launchKey is the key the links are signed with: pbx-wui.key's in the
// runtime folder, made when missing, only its user may read it.
func launchKey(places disk.Places) ([]byte, error) {
	text, err := transport.TokenFile(filepath.Join(places.Runtime, KeyFile))
	if err != nil {
		return nil, err
	}
	return []byte(text), nil
}

// giveLink prints a new launch link ("link"), or opens it in the default
// browser ("open") through a page in the runtime folder that sends the
// browser on, so that the link is never on a command line other users of
// the machine may read (xdg-open's, the browser's). With sign-in off, the
// page's plain address, printed or opened as it is: it holds no secret.
func giveLink(how string, places disk.Places, settings Config) error {
	scheme := "http"
	if settings.TLS.Certificate != "" {
		scheme = "https"
	}
	address := pageAddress(scheme, settings.Listen)
	if !settings.SignIn {
		if how == "link" {
			fmt.Println(address)
			return nil
		}
		return openAddress(address)
	}
	key, err := launchKey(places)
	if err != nil {
		return err
	}
	link, err := httpserver.LaunchLink(key, address)
	if err != nil {
		return err
	}
	if how == "link" {
		fmt.Println(link)
		return nil
	}
	page, err := writeOpenPage(places.Runtime, link)
	if err != nil {
		return err
	}
	return open.File(page)
}

// openAddress opens the page's plain address in the default browser; a
// variable, for tests.
var openAddress = func(address string) error { return open.URI(address, "http", "https") }

// writeOpenPage writes pbx-wui-open.html in folder, only the user may read
// it, a page refreshing to link at once, and returns its path.
func writeOpenPage(folder, link string) (string, error) {
	if err := os.MkdirAll(folder, 0o700); err != nil {
		return "", err
	}
	page := filepath.Join(folder, "pbx-wui-open.html")
	escaped := strings.NewReplacer("&", "&amp;", `"`, "&quot;", "<", "&lt;", ">", "&gt;").Replace(link)
	content := "<!doctype html><meta charset=utf-8><meta name=referrer content=no-referrer><meta http-equiv=refresh content=\"0;url=" + escaped + "\"><title>comms-pbx</title><a href=\"" + escaped + "\">comms-pbx</a>\n"
	os.Remove(page)
	file, err := os.OpenFile(page, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return "", err
	}
	if _, err := file.WriteString(content); err != nil {
		file.Close()
		return "", err
	}
	return page, file.Close()
}

// pageAddress is the page's address for a link, from where the server
// listens: an address of every interface (0.0.0.0, ::, none) is reached at
// 127.0.0.1 (a browser on another machine uses one of Hosts instead).
func pageAddress(scheme, listen string) string {
	host, port, err := net.SplitHostPort(listen)
	if err != nil {
		return scheme + "://" + listen + "/"
	}
	if ip := net.ParseIP(host); host == "" || ip != nil && ip.IsUnspecified() {
		host = "127.0.0.1"
	}
	return scheme + "://" + net.JoinHostPort(host, port) + "/"
}

// places are comms-pbx's folders, as pbxd takes them: the machine's
// service folders as root, the user's otherwise.
func places() (disk.Places, error) {
	if os.Geteuid() == 0 {
		return disk.ServicePlaces("comms-pbx")
	}
	return disk.UserPlaces("comms-pbx")
}

func fail(err error) {
	fmt.Fprintln(os.Stderr, "pbx-wui:", err)
	os.Exit(1)
}
