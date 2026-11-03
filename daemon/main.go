// Command pbxd is comms-pbx's daemon: the whole PBX in one process (design
// D9). This first version holds the store (tenants, users, sessions, the
// audit log) and serves pbxapi to its clients (the TUI, GUI, WUI, pbxctl)
// over goframework's application protocol; SIP, media and the call engine
// come next (design D12).
//
// Its folders are the machine's service folders when it runs as root
// (goframework.io/vfs-source-disk's ServicePlaces for "comms-pbx", which
// take systemd's StateDirectory and the like), the user's otherwise:
// pbxd.json in the config folder configures it (Config), the environment's
// PBXD_* override that; the database is pbx.db in the data folder.
//
// Clients on pbxd's Unix socket (pbxd.sock in the runtime folder, which
// only pbxd's user and root reach) come in as the machine's administrator.
// Other listeners, such as wss://0.0.0.0:7444/clients, admit everyone, and
// everyone but those signed in may only sign in.
package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"github.com/codemodify/comms-pbx/internal/service"
	"github.com/codemodify/comms-pbx/internal/store"
	"github.com/codemodify/comms-pbx/pbxapi"
	app "goframework.io/app-as-service-w-plugins"
	"goframework.io/app-spec/protocol"
	config "goframework.io/config-json"
	source "goframework.io/config-source-file"
	logconfig "goframework.io/logging-config"
	"goframework.io/vfs"
	disk "goframework.io/vfs-source-disk"

	// tls://, wss:// and ws:// listeners, when the configuration has them
	_ "goframework.io/app-spec/protocol/transport/tls"
	_ "goframework.io/app-spec/protocol/transport/websocket"
)

// Version is pbxd's version.
const Version = "0.1.0"

// Name is the application's name, which its folders and lock are named
// after.
const Name = "comms-pbx"

// Config is pbxd.json.
type Config struct {
	// Listen are where clients connect; by default the Unix socket
	// pbxd.sock in the runtime folder. Add "wss://0.0.0.0:7444/clients"
	// (with TLS) for UIs on other machines.
	Listen []string `json:"listen,omitempty"`
	// TLS are the certificate and key of tls:// and wss:// listeners.
	TLS protocol.TLSFiles `json:"tls,omitempty"`
	// Origins are the web pages allowed to connect over WebSocket.
	Origins []string `json:"origins,omitempty"`
	// Database is the SQLite file; pbx.db in the data folder by default.
	Database string `json:"database,omitempty"`
}

func main() {
	places, err := Places()
	if err != nil {
		fail(err)
	}
	var settings Config
	if _, err := config.Load(&settings,
		source.Open(filepath.Join(places.Config, "pbxd.json")),
		source.Environment("PBXD"),
	); err != nil {
		fail(err)
	}
	if len(settings.Listen) == 0 {
		settings.Listen = []string{SocketAddress(places.Runtime)}
	}
	if settings.Database == "" {
		settings.Database = filepath.Join(places.Data, "pbx.db")
	}
	// one pbxd a database: two would each run calls of their own
	lock, err := disk.Single(context.Background(), Name)
	if errors.Is(err, vfs.ErrLocked) {
		fail(errors.New("another pbxd runs"))
	} else if err != nil {
		fail(err)
	}
	defer lock.Unlock()

	var db *store.Store
	var clients *app.Clients
	app.Run(app.App[Config]{
		Name:    "pbxd",
		Version: Version,
		Config:  settings,
		Logging: logconfig.Config{Level: logconfig.Info},
		Start: func(ctx context.Context, a *app.Context[Config]) error {
			config := a.Config()
			for _, folder := range []string{filepath.Dir(config.Database), places.Runtime} {
				if err := disk.MkdirAll(folder, 0o700); err != nil {
					return err
				}
			}
			var err error
			if db, err = store.Open(ctx, config.Database); err != nil {
				return err
			}
			pbx := service.New(db, Version)
			clients = app.NewClients(app.ClientsConfig{
				Listen:  config.Listen,
				TLS:     config.TLS,
				Origins: config.Origins,
				Admit:   pbx.Admit, // the Unix socket's clients are the machine's administrator

			},
				app.Implement[pbxapi.Session](pbx.Session(), pbxapi.Version),
				app.Implement[pbxapi.System](pbx.System(), pbxapi.Version),
				app.Implement[pbxapi.Tenants](pbx.Tenants(), pbxapi.Version),
				app.Implement[pbxapi.Users](pbx.Users(), pbxapi.Version),
				app.Implement[pbxapi.Audit](pbx.Audit(), pbxapi.Version),
				app.Implement[pbxapi.Config](pbx.Config(), pbxapi.Version),
			)
			pbx.SetClients(clients)
			if err := clients.Start(ctx, app.Info{Name: a.Name, Version: a.Version}, a.LogPipe()); err != nil {
				db.Close()
				return err
			}
			a.Log.Infof("pbxd %s: database %s, serving clients at %v", Version, config.Database, config.Listen)
			return nil
		},
		Run: func(ctx context.Context, a *app.Context[Config]) error {
			// expired sessions are forgotten hourly
			ticker := time.NewTicker(time.Hour)
			defer ticker.Stop()
			for {
				if n, err := db.DeleteExpiredSessions(ctx, time.Now()); err != nil && ctx.Err() == nil {
					a.Log.Warningf("forgetting expired sessions: %v", err)
				} else if n > 0 {
					a.Log.Infof("forgot %d expired sessions", n)
				}
				select {
				case <-ctx.Done():
					return nil
				case <-ticker.C:
				}
			}
		},
		Stop: func(ctx context.Context, a *app.Context[Config]) error {
			clients.Stop(ctx)
			return db.Close()
		},
	}, nil)
}

// Places are pbxd's folders: the machine's service folders as root, the
// user's otherwise.
func Places() (disk.Places, error) {
	if os.Geteuid() == 0 {
		return disk.ServicePlaces(Name)
	}
	return disk.UserPlaces(Name)
}

// SocketAddress is pbxd's Unix socket in the runtime folder.
func SocketAddress(runtime string) string {
	return "unix://" + filepath.ToSlash(filepath.Join(runtime, pbxapi.SocketName))
}

func fail(err error) {
	fmt.Fprintln(os.Stderr, "pbxd:", err)
	os.Exit(1)
}
