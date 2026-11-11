// Command pbxd is comms-pbx's daemon: the whole PBX in one process (design
// D9). This first version holds the store (tenants, users, sessions, the
// audit log) and serves pbxapi to its clients (the TUI, GUI, WUI, pbxctl)
// over goframework's application protocol, registers phones over SIP and
// takes their calls through the call engine (internal/sipserver and
// internal/media, on goframework's networking-sip and networking-rtp:
// design D13). Prompts are WAV files in the data folder's prompts/,
// voicemail messages go to its voicemail/.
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
	"net/netip"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/codemodify/comms-pbx/internal/guard"
	"github.com/codemodify/comms-pbx/internal/media"
	"github.com/codemodify/comms-pbx/internal/registrar"
	"github.com/codemodify/comms-pbx/internal/service"
	"github.com/codemodify/comms-pbx/internal/sipserver"
	"github.com/codemodify/comms-pbx/internal/store"
	"github.com/codemodify/comms-pbx/pbxapi"
	app "goframework.io/app-as-service-w-plugins"
	"goframework.io/app-spec/kit/clienthost"
	"goframework.io/app-spec/protocol"
	email "goframework.io/codecs-text-email"
	config "goframework.io/config-json"
	source "goframework.io/config-source-file"
	logconfig "goframework.io/logging-config"
	connections "goframework.io/networking-connections"
	httpserver "goframework.io/networking-http-server"
	smtp "goframework.io/networking-smtp"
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
	// Origins are the web pages allowed to connect over WebSocket, beyond
	// those of WUI.
	Origins []string `json:"origins,omitempty"`
	// Database is the SQLite file; pbx.db in the data folder by default.
	Database string `json:"database,omitempty"`
	// WUI is where pbx-wui serves the web UI's page, when there is one: the
	// page's origins, httpserver.OriginsOf of its listen and hosts (the
	// rule pbx-wui keeps too), may connect.
	WUI *WUI `json:"wui,omitempty"`
	// Proxies are where pbx-wui, or a proxy ending TLS in front of pbxd,
	// connects from: pbxd takes their word on each browser's address, for
	// throttling sign-ins (clienthost's Proxies.Trusted: addresses, networks
	// or "loopback"). By default "loopback" when wui is set, pbx-wui on this
	// machine; none otherwise, or when it is [].
	Proxies []string `json:"proxies,omitempty"`
	// Web was where pbxd served the page itself; pbx-wui serves it now, and
	// pbxd refuses to start with it, saying so.
	Web *Web `json:"web,omitempty"`
	// SIP is how phones reach the PBX (milestone 2 on: design D13).
	SIP SIP `json:"sip,omitempty"`
	// Media is where calls' audio flows (milestone 3 on).
	Media Media `json:"media,omitempty"`
	// Mail is the submission server voicemail's e-mail goes through; none
	// is sent without it.
	Mail *Mail `json:"mail,omitempty"`
}

// Mail is a submission server (RFC 6409): implicit TLS on 465, STARTTLS
// otherwise.
type Mail struct {
	// Server is "smtp.example.com:587".
	Server   string `json:"server"`
	Username string `json:"username,omitempty"`
	Password string `json:"password,omitempty"`
	// From is the sender: "PBX <pbx@example.com>".
	From string `json:"from"`
}

// Media are the RTP settings.
type Media struct {
	// Address is the address phones send audio to, when the one they
	// reached pbxd's SIP at is not it: a NAT's public address.
	Address string `json:"address,omitempty"`
	// FirstPort and LastPort bound RTP's ports: 10000 to 20000 by default.
	FirstPort int `json:"firstPort,omitempty"`
	LastPort  int `json:"lastPort,omitempty"`
}

// SIP are the telephony settings.
type SIP struct {
	// Listen are where phones reach the PBX: "udp://:5060" and
	// "tcp://:5060" by default; add "tls://:5061" (with Config.TLS) and
	// "wss://:8089/sip" for browsers.
	Listen []string `json:"listen,omitempty"`
	// Advertise maps a listener to the address a NAT in front of the PBX
	// shows the phones: {"udp://:5060": "203.0.113.5:5060"}.
	Advertise map[string]string `json:"advertise,omitempty"`
	// Domain is the base of tenants' SIP domains: phones of tenant acme
	// register to acme.<Domain>.
	Domain string `json:"domain,omitempty"`
	// DefaultTenant is the slug of the tenant any other domain (the PBX's
	// address) belongs to: a one-company install's.
	DefaultTenant string `json:"defaultTenant,omitempty"`
	// Allow are networks the guard never bans (the office, the carrier).
	Allow []string `json:"allow,omitempty"`
}

// WUI is where pbx-wui is reached: its listen and hosts, as pbx-wui.json
// gives them.
type WUI struct {
	// Listen is its address: "127.0.0.1:7480", ":443".
	Listen string `json:"listen"`
	// Hosts are more names it is reached by ("pbx.example.com").
	Hosts []string `json:"hosts,omitempty"`
}

// Web is the "web" object of pbxd.json before pbx-wui, read to tell what
// replaces it.
type Web struct {
	Listen  string `json:"listen"`
	URL     string `json:"url,omitempty"`
	Clients string `json:"clients,omitempty"`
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
	for _, address := range settings.Listen {
		// a Unix socket's clients are the machine's administrator: only a
		// socket with a file, whose permissions keep others out, may be one
		if strings.HasPrefix(address, "unix://@") {
			fail(fmt.Errorf("listen %s: an abstract socket has no permissions, so anyone on this machine would be its administrator: use a socket with a file", address))
		}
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
	var telephony service.Telephony
	var sipServer *sipserver.Server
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
			var allow []netip.Prefix
			for _, network := range config.SIP.Allow {
				prefix, err := netip.ParsePrefix(network)
				if err != nil {
					db.Close()
					return fmt.Errorf("sip: allow %q: %w", network, err)
				}
				allow = append(allow, prefix)
			}
			telephony = service.Telephony{Directory: registrar.NewDirectory(), Location: registrar.NewLocation(), Guard: guard.New(guard.Settings{Allow: allow}),
				Voicemail: filepath.Join(places.Data, "voicemail")}
			telephony.Guard.OnBan = func(ban guard.Ban) {
				a.Log.Warningf("banned %s until %s: %s", ban.Address, ban.Until.Format(time.DateTime), ban.Reason)
			}
			if err := pbx.SetTelephony(ctx, telephony); err != nil {
				db.Close()
				return err
			}
			origins, err := clientOrigins(&config)
			if err != nil {
				db.Close()
				return err
			}
			clients = app.NewClients(app.ClientsConfig{
				Listen:  config.Listen,
				TLS:     config.TLS,
				Origins: origins,
				Proxies: clientProxies(&config),
				// the Unix socket's clients are the machine's administrator
				LocalSockets: true,
				Admit:        pbx.Admit,
				// each client's own states, what it may see (R13)
				Connected: pbx.Connected,
			},
				app.Implement[pbxapi.Auth](pbx.Auth(), pbxapi.Version),
				app.Implement[pbxapi.System](pbx.System(), pbxapi.Version),
				app.Implement[pbxapi.Tenants](pbx.Tenants(), pbxapi.Version),
				app.Implement[pbxapi.Users](pbx.Users(), pbxapi.Version),
				app.Implement[pbxapi.Audit](pbx.Audit(), pbxapi.Version),
				app.Implement[pbxapi.Config](pbx.Config(), pbxapi.Version),
				app.Implement[pbxapi.Live](pbx.Live(), pbxapi.Version),
				app.Implement[pbxapi.Calls](pbx.Calls(), pbxapi.Version),
				app.Implement[pbxapi.Control](pbx.Control(), pbxapi.Version),
			)
			pbx.SetClients(clients)
			if err := clients.Start(ctx, app.Info{Name: a.Name, Version: a.Version}, a.LogPipe()); err != nil {
				db.Close()
				return err
			}
			a.Log.Infof("pbxd %s: database %s, serving clients at %v", Version, config.Database, config.Listen)
			if sipServer, err = startSIP(&config, places, telephony, pbx, a.Log); err != nil {
				clients.Stop(ctx)
				db.Close()
				return fmt.Errorf("sip: %w", err)
			}
			pbx.SetSIP(sipServer)
			a.Log.Infof("SIP at %v", sipServer.Listeners())
			if config.SIP.Domain == "" && config.SIP.DefaultTenant == "" {
				a.Log.Warningf("sip: neither domain nor defaultTenant is set in pbxd.json, so no phone can register")
			}
			return nil
		},
		Run: func(ctx context.Context, a *app.Context[Config]) error {
			// expired sessions are forgotten each hour (expired
			// registrations by the SIP server)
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
			if sipServer != nil {
				sipServer.Close()
			}
			clients.Stop(ctx)
			return db.Close()
		},
	}, nil)
}

// startSIP starts the SIP server on the configuration's listeners.
func startSIP(config *Config, places disk.Places, telephony service.Telephony, pbx *service.Service, log sipserver.Log) (*sipserver.Server, error) {
	listen := config.SIP.Listen
	if len(listen) == 0 {
		listen = []string{"udp://:5060", "tcp://:5060"}
	}
	settings := sipserver.Settings{
		Listen: listen, Advertise: config.SIP.Advertise, Origins: config.Origins,
		Domains:   registrar.Domains{Base: config.SIP.Domain, Default: config.SIP.DefaultTenant},
		Directory: telephony.Directory, Location: telephony.Location, Guard: telephony.Guard,
		Changed:   func(tenantID string) { pbx.RegistrationsChanged(context.Background(), tenantID) },
		Log:       log,
		Calls:     pbx,
		Voicemail: telephony.Voicemail,
	}
	mediaSettings := media.Settings{First: config.Media.FirstPort, Last: config.Media.LastPort, Prompts: filepath.Join(places.Data, "prompts")}
	if config.Media.Address != "" {
		address, err := netip.ParseAddr(config.Media.Address)
		if err != nil {
			return nil, fmt.Errorf("media: address %q: %w", config.Media.Address, err)
		}
		mediaSettings.Address = address
	}
	if (mediaSettings.First == 0) != (mediaSettings.Last == 0) || mediaSettings.First > mediaSettings.Last || mediaSettings.First%2 != 0 {
		return nil, fmt.Errorf("media: ports %d to %d: give both, the first even and below the last", mediaSettings.First, mediaSettings.Last)
	}
	if config.Mail != nil {
		if err := startMail(config.Mail, places, &settings, log); err != nil {
			return nil, err
		}
	}
	settings.Media = media.New(mediaSettings)
	if slices.ContainsFunc(listen, func(address string) bool {
		return strings.HasPrefix(address, "tls://") || strings.HasPrefix(address, "wss://")
	}) {
		tlsConfig, err := connections.TLSFiles{Certificate: config.TLS.Certificate, Key: config.TLS.Key}.Config()
		if err != nil {
			return nil, err
		}
		settings.TLS = tlsConfig
	}
	server, err := sipserver.Start(settings)
	if err != nil {
		settings.Media.Close()
	}
	return server, err
}

// startMail gives the SIP server e-mail through goframework's SMTP queue,
// kept on disk in the data folder's mail/ until delivered (tried again
// after temporary failures, across restarts), for as long as pbxd runs.
func startMail(config *Mail, places disk.Places, settings *sipserver.Settings, log sipserver.Log) error {
	from, err := email.ParseAddress(config.From)
	if err != nil {
		return fmt.Errorf("mail: from %q: %w", config.From, err)
	}
	store, err := disk.Create(filepath.Join(places.Data, "mail"), 0o700)
	if err != nil {
		return fmt.Errorf("mail: %w", err)
	}
	var auth smtp.Auth
	if config.Username != "" {
		auth = smtp.Password(config.Username, config.Password)
	}
	queue, err := smtp.NewQueue(smtp.QueueSettings{
		Store:    store,
		Address:  config.Server,
		Settings: smtp.Settings{Auth: auth},
		Observe: func(event smtp.Event) {
			if event.Err != nil {
				log.Warningf("mail %s to %v: %s: %v", event.ID, event.To, event.Kind, event.Err)
			}
		},
	})
	if err != nil {
		return fmt.Errorf("mail: %w", err)
	}
	go queue.Run(context.Background()) // as long as pbxd: what is queued waits on disk
	settings.MailFrom = *from
	settings.Mail = func(ctx context.Context, message *email.Message) error {
		_, err := queue.Enqueue(ctx, message)
		return err
	}
	return nil
}

// clientOrigins are the origins of the web pages that may connect: the
// configuration's, and pbx-wui's page's, httpserver.OriginsOf its address
// and names, as pbx-wui makes its own. pbx-wui passes its page's WebSocket
// on to a ws:// or wss:// listener, so the configuration needs one; a name
// that is not a Host value (host[:port]) is an error, and so is "web",
// which pbx-wui replaced.
func clientOrigins(config *Config) (origins []string, err error) {
	if config.Web != nil {
		return nil, errors.New(`web: pbx-wui serves the web UI's page now: move web's listen to pbx-wui.json, with the names the page is reached by in its hosts, and put the same listen and hosts in pbxd.json's "wui" in place of "web"`)
	}
	origins = slices.Clone(config.Origins)
	if config.WUI == nil {
		return origins, nil
	}
	if !slices.ContainsFunc(config.Listen, func(address string) bool {
		return strings.HasPrefix(address, "ws://") || strings.HasPrefix(address, "wss://")
	}) {
		return nil, errors.New("wui: pbx-wui passes the page's connection on to a ws:// or wss:// listener: add one to listen (ws://127.0.0.1:7444/clients)")
	}
	defer func() { // OriginsOf panics on such a name
		if problem := recover(); problem != nil {
			origins, err = nil, fmt.Errorf("wui: the web UI's names (listen %q, hosts %q): %v", config.WUI.Listen, config.WUI.Hosts, problem)
		}
	}()
	return append(origins, httpserver.OriginsOf(config.WUI.Listen, config.WUI.Hosts...)...), nil
}

// clientProxies are the proxies whose word pbxd takes on where its clients
// are: the configuration's, or, with a web UI, the loopback interface
// pbx-wui on this machine connects from (R47).
func clientProxies(config *Config) clienthost.Proxies {
	if config.Proxies == nil && config.WUI != nil {
		return clienthost.Proxies{Trusted: []string{clienthost.Loopback}}
	}
	return clienthost.Proxies{Trusted: config.Proxies}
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
