package service_test

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/codemodify/comms-pbx/internal/guard"
	"github.com/codemodify/comms-pbx/internal/registrar"
	"github.com/codemodify/comms-pbx/internal/service"
	"github.com/codemodify/comms-pbx/internal/store"
	"github.com/codemodify/comms-pbx/pbxapi"
	client "goframework.io/app-plugin/client"
	"goframework.io/app-spec/kit/clienthost"
	"goframework.io/app-spec/protocol"
	wsnet "goframework.io/app-spec/protocol/transport/websocket"
	ws "goframework.io/networking-websocket"
)

// pbx is a pbxd in the test: its store, its clients on a Unix socket and a
// ws:// listener, which stand for the network.
type pbx struct {
	socket, network string
}

// telephony is the SIP side's state of the pbxd start makes last.
var telephony service.Telephony

// db is the store of the pbxd start makes last.
var db *store.Store

// svc is the service of the pbxd start makes last.
var svc *service.Service

func start(t *testing.T) pbx {
	t.Helper()
	ctx := context.Background()
	folder, err := os.MkdirTemp("", "pbx") // short: a socket's path has at most 108 bytes
	if err != nil {
		t.Fatal(err)
	}
	telephony = service.Telephony{Directory: registrar.NewDirectory(), Location: registrar.NewLocation(), Guard: guard.New(guard.Settings{}),
		Voicemail: filepath.Join(folder, "voicemail")}
	t.Cleanup(func() { os.RemoveAll(folder) })
	db, err = store.Open(ctx, filepath.Join(folder, "pbx.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	pbx := service.New(db, "test")
	svc = pbx
	socket := "unix://" + filepath.Join(folder, "pbxd.sock")
	clients := clienthost.NewClients(clienthost.ClientsConfig{
		Listen:       []string{socket, "ws://127.0.0.1:0/clients"},
		LocalSockets: true,
		Admit:        pbx.Admit,
		Connected:    pbx.Connected,
		// pbx-wui on this machine, as pbxd has it with a "wui" (R47)
		Proxies: clienthost.Proxies{Trusted: []string{clienthost.Loopback}},
	},
		protocol.Implement[pbxapi.Auth](pbx.Auth(), pbxapi.Version),
		protocol.Implement[pbxapi.System](pbx.System(), pbxapi.Version),
		protocol.Implement[pbxapi.Tenants](pbx.Tenants(), pbxapi.Version),
		protocol.Implement[pbxapi.Users](pbx.Users(), pbxapi.Version),
		protocol.Implement[pbxapi.Audit](pbx.Audit(), pbxapi.Version),
		protocol.Implement[pbxapi.Config](pbx.Config(), pbxapi.Version),
		protocol.Implement[pbxapi.Live](pbx.Live(), pbxapi.Version),
		protocol.Implement[pbxapi.Calls](pbx.Calls(), pbxapi.Version),
		protocol.Implement[pbxapi.Control](pbx.Control(), pbxapi.Version),
	)
	pbx.SetClients(clients)
	if err := pbx.SetTelephony(ctx, telephony); err != nil {
		t.Fatal(err)
	}
	if err := clients.Start(ctx, protocol.Info{Name: "pbxd", Version: "test"}, nil); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { clients.Stop(context.Background()) })
	return pbxAt(socket, "ws://"+clients.Addresses()[1].String()+"/clients")
}

func pbxAt(socket, network string) pbx { return pbx{socket: socket, network: network} }

// apis are one connection's stubs.
type apis struct {
	connection *client.Connection
	auth       pbxapi.Auth
	system     pbxapi.System
	tenants    pbxapi.Tenants
	users      pbxapi.Users
	audit      pbxapi.Audit
	config     pbxapi.Config
	live       pbxapi.Live
	calls      pbxapi.Calls
	control    pbxapi.Control
}

func connect(t *testing.T, address, token string, parts ...client.Part) (apis, error) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	connection, err := client.Connect(ctx, client.Options{Address: address, Name: "test", Version: "test", Token: token}, parts...)
	if err != nil {
		return apis{}, err
	}
	t.Cleanup(func() { connection.Close() })
	return apis{connection, pbxapi.NewAuth(connection), pbxapi.NewSystem(connection), pbxapi.NewTenants(connection),
		pbxapi.NewUsers(connection), pbxapi.NewAudit(connection), pbxapi.NewConfig(connection), pbxapi.NewLive(connection), pbxapi.NewCalls(connection), pbxapi.NewControl(connection)}, nil
}

// must is value, panicking (failing the test, with the stack) on err.
func must[T any](value T, err error) T {
	if err != nil {
		panic(err)
	}
	return value
}

func wantErr(t *testing.T, what string, err, want error) {
	t.Helper()
	if !errors.Is(err, want) {
		t.Fatalf("%s: %v, want %v", what, err, want)
	}
}

const password = "a long enough password"

func TestAccessAcrossTenants(t *testing.T) {
	ctx := context.Background()
	pbx := start(t)

	// the Unix socket's client is the machine's administrator
	local := must(connect(t, pbx.socket, ""))
	me := must(local.auth.Me(ctx))
	if !me.Local || me.Role != pbxapi.RoleProvider {
		t.Fatalf("local Me = %+v", me)
	}
	acme := must(local.tenants.Create(ctx, pbxapi.TenantInput{Slug: "Acme", Name: "Acme Inc."}))
	globex := must(local.tenants.Create(ctx, pbxapi.TenantInput{Slug: "globex", Name: "Globex"}))
	if acme.Slug != "acme" {
		t.Fatalf("slug %q", acme.Slug)
	}
	_, err := local.tenants.Create(ctx, pbxapi.TenantInput{Slug: "acme", Name: "Again"})
	wantErr(t, "a second acme", err, pbxapi.ErrExists)
	_, err = local.tenants.Create(ctx, pbxapi.TenantInput{Slug: "-bad", Name: "Bad"})
	wantErr(t, "a bad slug", err, pbxapi.ErrInvalid)
	must(local.users.Create(ctx, pbxapi.UserInput{TenantID: acme.ID, Username: "alice", Role: pbxapi.RoleAdmin, Password: password}))
	bob := must(local.users.Create(ctx, pbxapi.UserInput{TenantID: acme.ID, Username: "bob", Role: pbxapi.RoleUser, Password: password}))
	gina := must(local.users.Create(ctx, pbxapi.UserInput{TenantID: globex.ID, Username: "gina", Role: pbxapi.RoleAdmin, Password: password}))
	_, err = local.users.Create(ctx, pbxapi.UserInput{TenantID: acme.ID, Username: "eve", Role: pbxapi.RoleProvider, Password: password})
	wantErr(t, "a provider in a tenant", err, pbxapi.ErrInvalid)
	_, err = local.users.Create(ctx, pbxapi.UserInput{TenantID: acme.ID, Username: "eve", Role: pbxapi.RoleUser, Password: "short"})
	wantErr(t, "a short password", err, pbxapi.ErrInvalid)

	// the network's client may only sign in
	anonymous := must(connect(t, pbx.network, ""))
	_, err = anonymous.auth.Me(ctx)
	wantErr(t, "anonymous Me", err, pbxapi.ErrNotSignedIn)
	_, err = anonymous.tenants.List(ctx)
	wantErr(t, "anonymous tenants", err, pbxapi.ErrNotSignedIn)
	_, err = anonymous.auth.SignIn(ctx, pbxapi.SignInInput{Login: "alice@acme", Password: "wrong password!"})
	wantErr(t, "a wrong password", err, pbxapi.ErrBadCredentials)
	_, err = anonymous.auth.SignIn(ctx, pbxapi.SignInInput{Login: "alice@nowhere", Password: password})
	wantErr(t, "an unknown tenant", err, pbxapi.ErrBadCredentials)
	signed := must(anonymous.auth.SignIn(ctx, pbxapi.SignInInput{Login: "Alice@ACME", Password: password, Client: "test"}))
	if signed.Token == "" || signed.User.Username != "alice" {
		t.Fatalf("SignIn = %+v", signed)
	}

	// alice, admin of acme
	alice := must(connect(t, pbx.network, signed.Token))
	me = must(alice.auth.Me(ctx))
	if me.Local || me.Role != pbxapi.RoleAdmin || me.Tenant == nil || me.Tenant.Slug != "acme" {
		t.Fatalf("alice Me = %+v", me)
	}
	if tenants := must(alice.tenants.List(ctx)); len(tenants) != 1 || tenants[0].ID != acme.ID {
		t.Fatalf("alice's tenants %+v", tenants)
	}
	if users := must(alice.users.List(ctx, acme.ID)); len(users) != 2 {
		t.Fatalf("acme's users %+v", users)
	}
	_, err = alice.users.List(ctx, globex.ID)
	wantErr(t, "alice lists globex", err, pbxapi.ErrForbidden)
	_, err = alice.users.List(ctx, "")
	wantErr(t, "alice lists the providers", err, pbxapi.ErrForbidden)
	_, err = alice.tenants.Create(ctx, pbxapi.TenantInput{Slug: "mine", Name: "Mine"})
	wantErr(t, "alice makes a tenant", err, pbxapi.ErrForbidden)
	_, err = alice.users.Create(ctx, pbxapi.UserInput{Username: "root", Role: pbxapi.RoleProvider, Password: password})
	wantErr(t, "alice makes a provider", err, pbxapi.ErrForbidden)
	_, err = alice.users.Update(ctx, pbxapi.User{ID: gina.ID, Role: pbxapi.RoleUser})
	wantErr(t, "alice changes gina", err, pbxapi.ErrNotFound)
	_, err = alice.users.Update(ctx, pbxapi.User{ID: signed.User.ID, Role: pbxapi.RoleUser})
	wantErr(t, "alice demotes herself", err, pbxapi.ErrInvalid)
	bob.DisplayName = "Bob B."
	if updated := must(alice.users.Update(ctx, bob)); updated.DisplayName != "Bob B." {
		t.Fatalf("bob %+v", updated)
	}
	entries := must(alice.audit.List(ctx, pbxapi.AuditQuery{}))
	for _, entry := range entries {
		if entry.TenantID != acme.ID {
			t.Fatalf("alice sees %+v", entry)
		}
	}
	if len(entries) == 0 || entries[0].Actor != "alice@acme" || entries[0].Action != "user.update" {
		t.Fatalf("acme's audit %+v", entries)
	}
	if info := must(alice.system.Info(ctx)); info.Tenants != 0 || info.Users != 0 || info.API != pbxapi.Version {
		t.Fatalf("an admin's Info = %+v: the install's size is the provider's", info)
	}
	if info := must(local.system.Info(ctx)); info.Tenants != 2 || info.Users != 3 {
		t.Fatalf("the provider's Info = %+v", info)
	}

	// bob, a user, reads nobody
	bobSigned := must(anonymous.auth.SignIn(ctx, pbxapi.SignInInput{Login: "bob@acme", Password: password}))
	bobAPIs := must(connect(t, pbx.network, bobSigned.Token))
	_, err = bobAPIs.users.List(ctx, acme.ID)
	wantErr(t, "bob lists acme", err, pbxapi.ErrForbidden)
	_, err = bobAPIs.audit.List(ctx, pbxapi.AuditQuery{})
	wantErr(t, "bob reads the audit", err, pbxapi.ErrForbidden)
}

func TestChangesReachOnlyThoseWhoMaySeeThem(t *testing.T) {
	ctx := context.Background()
	pbx := start(t)
	local := must(connect(t, pbx.socket, ""))
	acme := must(local.tenants.Create(ctx, pbxapi.TenantInput{Slug: "acme", Name: "Acme"}))
	globex := must(local.tenants.Create(ctx, pbxapi.TenantInput{Slug: "globex", Name: "Globex"}))
	must(local.users.Create(ctx, pbxapi.UserInput{TenantID: acme.ID, Username: "alice", Role: pbxapi.RoleAdmin, Password: password}))
	anonymous := must(connect(t, pbx.network, ""))
	signed := must(anonymous.auth.SignIn(ctx, pbxapi.SignInInput{Login: "alice@acme", Password: password}))
	changes := make(chan pbxapi.Change, 10)
	must(connect(t, pbx.network, signed.Token, client.OnEvent(pbxapi.ChangedEvent, func(_ context.Context, change pbxapi.Change) { changes <- change })))

	must(local.users.Create(ctx, pbxapi.UserInput{TenantID: globex.ID, Username: "gina", Role: pbxapi.RoleUser, Password: password}))
	carol := must(local.users.Create(ctx, pbxapi.UserInput{TenantID: acme.ID, Username: "carol", Role: pbxapi.RoleUser, Password: password}))
	select {
	case change := <-changes:
		if change.ID != carol.ID || change.Kind != "user" || change.Op != "created" {
			t.Fatalf("alice heard %+v, want carol's creation (and never gina's)", change)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("alice heard nothing")
	}
}

func TestSessionsEnd(t *testing.T) {
	ctx := context.Background()
	pbx := start(t)
	local := must(connect(t, pbx.socket, ""))
	acme := must(local.tenants.Create(ctx, pbxapi.TenantInput{Slug: "acme", Name: "Acme"}))
	alice := must(local.users.Create(ctx, pbxapi.UserInput{TenantID: acme.ID, Username: "alice", Role: pbxapi.RoleAdmin, Password: password}))
	anonymous := must(connect(t, pbx.network, ""))

	// signing out ends the token, and the connection with it
	signed := must(anonymous.auth.SignIn(ctx, pbxapi.SignInInput{Login: "alice@acme", Password: password}))
	connected := must(connect(t, pbx.network, signed.Token))
	if err := connected.auth.SignOut(ctx); err != nil {
		t.Fatal(err)
	}
	select {
	case <-connected.connection.Done():
	case <-time.After(5 * time.Second):
		t.Fatal("the connection outlived its session")
	}
	if _, err := connect(t, pbx.network, signed.Token); err == nil {
		t.Fatal("a signed-out token connected")
	}

	// disabling alice ends her sessions
	signed = must(anonymous.auth.SignIn(ctx, pbxapi.SignInInput{Login: "alice@acme", Password: password}))
	connected = must(connect(t, pbx.network, signed.Token))
	alice.Disabled = true
	must(local.users.Update(ctx, alice))
	select {
	case <-connected.connection.Done():
	case <-time.After(5 * time.Second):
		t.Fatal("a disabled user's connection stayed")
	}
	_, err := anonymous.auth.SignIn(ctx, pbxapi.SignInInput{Login: "alice@acme", Password: password})
	wantErr(t, "a disabled user signs in", err, pbxapi.ErrBadCredentials)

	// a password changed by its owner ends their other sessions only
	alice.Disabled = false
	must(local.users.Update(ctx, alice))
	first := must(anonymous.auth.SignIn(ctx, pbxapi.SignInInput{Login: "alice@acme", Password: password}))
	second := must(anonymous.auth.SignIn(ctx, pbxapi.SignInInput{Login: "alice@acme", Password: password}))
	one := must(connect(t, pbx.network, first.Token))
	two := must(connect(t, pbx.network, second.Token))
	if err := one.auth.ChangePassword(ctx, pbxapi.ChangePasswordInput{Old: password, New: "another long password"}); err != nil {
		t.Fatal(err)
	}
	select {
	case <-two.connection.Done():
	case <-time.After(5 * time.Second):
		t.Fatal("the other session stayed")
	}
	if _, err := one.auth.Me(ctx); err != nil {
		t.Fatalf("the changing session ended: %v", err)
	}
}

func TestSignInThrottled(t *testing.T) {
	ctx := context.Background()
	pbx := start(t)
	local := must(connect(t, pbx.socket, ""))
	must(local.users.Create(ctx, pbxapi.UserInput{Username: "root", Role: pbxapi.RoleProvider, Password: password}))
	anonymous := must(connect(t, pbx.network, ""))
	for i := 0; i < 10; i++ {
		_, err := anonymous.auth.SignIn(ctx, pbxapi.SignInInput{Login: "root", Password: "wrong password!"})
		wantErr(t, "a wrong password", err, pbxapi.ErrBadCredentials)
	}
	_, err := anonymous.auth.SignIn(ctx, pbxapi.SignInInput{Login: "root", Password: password})
	wantErr(t, "the right password after ten wrong ones", err, pbxapi.ErrTooManyTries)
}

// Through pbx-wui each browser comes with its own address, which pbx-wui
// tells pbxd and pbxd takes from it (R47): one browser's wrong passwords
// lock out that login, from anywhere, and that browser's address, for any
// login, but not another browser's sign-in.
func TestSignInsThroughTheWebUIAreThrottledByAddressAndLogin(t *testing.T) {
	ctx := context.Background()
	pbx := start(t)
	local := must(connect(t, pbx.socket, ""))
	for _, username := range []string{"root", "ops", "dev"} {
		must(local.users.Create(ctx, pbxapi.UserInput{Username: username, Role: pbxapi.RoleProvider, Password: password}))
	}
	attacker := browserAt(t, pbx.network, "198.51.100.66:4000")
	for i := 0; i < 10; i++ {
		_, err := attacker.SignIn(ctx, pbxapi.SignInInput{Login: "root", Password: "wrong password!"})
		wantErr(t, "a wrong password", err, pbxapi.ErrBadCredentials)
	}
	_, err := attacker.SignIn(ctx, pbxapi.SignInInput{Login: "root", Password: password})
	wantErr(t, "the right password after ten wrong ones", err, pbxapi.ErrTooManyTries)
	another := browserAt(t, pbx.network, "[2001:db8::7]:4711")
	if _, err := another.SignIn(ctx, pbxapi.SignInInput{Login: "ops", Password: password}); err != nil {
		t.Errorf("another browser, another login: %v", err)
	}
	_, err = another.SignIn(ctx, pbxapi.SignInInput{Login: "root", Password: password})
	wantErr(t, "the throttled login from another browser", err, pbxapi.ErrTooManyTries)
	_, err = attacker.SignIn(ctx, pbxapi.SignInInput{Login: "dev", Password: password})
	wantErr(t, "another login from the throttled browser's address", err, pbxapi.ErrTooManyTries)
}

// A client straight on the loopback interface, which no proxy speaks for,
// is throttled by its address too, as any other: the interim that counted
// loopback sign-ins by login alone is gone (R47).
func TestSignInsOnTheLoopbackInterfaceAreThrottledByAddress(t *testing.T) {
	ctx := context.Background()
	pbx := start(t)
	local := must(connect(t, pbx.socket, ""))
	for _, username := range []string{"root", "dev"} {
		must(local.users.Create(ctx, pbxapi.UserInput{Username: username, Role: pbxapi.RoleProvider, Password: password}))
	}
	anonymous := must(connect(t, pbx.network, ""))
	for i := 0; i < 10; i++ {
		_, err := anonymous.auth.SignIn(ctx, pbxapi.SignInInput{Login: "root", Password: "wrong password!"})
		wantErr(t, "a wrong password", err, pbxapi.ErrBadCredentials)
	}
	another := must(connect(t, pbx.network, ""))
	_, err := another.auth.SignIn(ctx, pbxapi.SignInInput{Login: "dev", Password: password})
	wantErr(t, "another login from the same loopback address", err, pbxapi.ErrTooManyTries)
}

// browserAt connects to pbxd's network listener as pbx-wui passes on the
// page of a browser at address: from the loopback interface, which pbxd
// trusts, with the Forwarded header pbx-wui writes (httpserver.Forward).
// It returns the connection's Auth.
func browserAt(t *testing.T, network, address string) pbxapi.Auth {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	conn, err := ws.Dial(ctx, network, ws.Subprotocols(wsnet.Subprotocol), ws.ReadLimit(0),
		ws.Header(http.Header{"Forwarded": {`for="` + address + `";proto=https;host=pbx.example.com`}}))
	if err != nil {
		t.Fatal(err)
	}
	connection := conn.NetConn()
	if _, err := io.WriteString(connection, protocol.Magic); err != nil {
		t.Fatal(err)
	}
	welcomed := make(chan struct{})
	peer := protocol.NewPeer(connection, connection, protocol.Options{Role: protocol.PluginSide, Ready: true,
		Control: func(_ context.Context, method string, _ json.RawMessage) (any, error) {
			if method == protocol.MethodHello {
				defer close(welcomed)
				return protocol.Welcome{Protocol: protocol.Version, Plugin: protocol.Info{Name: "web", Version: "test"}}, nil
			}
			return nil, nil
		}})
	t.Cleanup(func() { peer.Close() })
	if err := peer.Control(ctx, protocol.MethodConnect, protocol.Connect{Name: "web"}, nil); err != nil {
		t.Fatal(err)
	}
	select {
	case <-welcomed:
	case <-ctx.Done():
		t.Fatal("no hello")
	}
	return pbxapi.NewAuth(rawCaller{peer})
}

// rawCaller is a raw protocol connection as the stubs call it.
type rawCaller struct{ *protocol.Peer }

func (rawCaller) Use(string, string) {}

func (thisRef rawCaller) Invoke(ctx context.Context, function string, in, out any) error {
	return thisRef.Call(ctx, function, in, out)
}

func TestSignInsAtOnceAreThrottled(t *testing.T) {
	ctx := context.Background()
	pbx := start(t)
	local := must(connect(t, pbx.socket, ""))
	must(local.users.Create(ctx, pbxapi.UserInput{Username: "root", Role: pbxapi.RoleProvider, Password: password}))
	anonymous := must(connect(t, pbx.network, ""))
	results := make(chan error, 40)
	for range 40 {
		go func() {
			_, err := anonymous.auth.SignIn(ctx, pbxapi.SignInInput{Login: "root", Password: "wrong password!"})
			results <- err
		}()
	}
	wrong := 0
	for range 40 {
		if errors.Is(<-results, pbxapi.ErrBadCredentials) {
			wrong++
		}
	}
	if wrong > 10 {
		t.Fatalf("%d passwords tried at once, at most 10", wrong)
	}
}
