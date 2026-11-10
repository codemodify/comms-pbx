// Command pbx-wui is comms-pbx's web UI (design D9): it serves the page,
// which shows the PBX pbxd keeps in a browser (as the terminal and desktop
// UIs show it), and passes the page's WebSocket on to pbxd, where the page
// signs in as at any of pbxd's network listeners.
//
// pbx-wui.json in comms-pbx's config folder (the machine's service folders
// as root, the user's otherwise, as pbxd's) configures it (Config), the
// environment's PBX_WUI_* override that. pbxd.json names the same address
// and names in its "wui" object, which its default origins are made of.
package main

import (
	"context"
	"crypto/tls"
	"fmt"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"time"

	"github.com/codemodify/comms-pbx/internal/wui"
	app "goframework.io/app-as-service"
	"goframework.io/app-spec/protocol"
	config "goframework.io/config-json"
	source "goframework.io/config-source-file"
	logconfig "goframework.io/logging-config"
	connections "goframework.io/networking-connections"
	httpserver "goframework.io/networking-http-server"
	disk "goframework.io/vfs-source-disk"
)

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
}

func main() {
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

	var listener net.Listener
	var web *httpserver.Server
	app.Run(app.App[Config]{
		Name:    "pbx-wui",
		Version: Version,
		Config:  settings,
		Logging: logconfig.Config{Level: logconfig.Info},
		Start: func(ctx context.Context, a *app.Context[Config]) error {
			settings := a.Config()
			handler, err := wui.New(wui.Config{Daemon: settings.Daemon, Page: wui.Files, Log: a.Log.Warningf, Listen: settings.Listen, Hosts: settings.Hosts})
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
