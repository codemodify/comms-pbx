// Package link is the Go UIs' connection to pbxd (the TUI and the GUI):
// where pbxd is, signing in, the token kept between runs, the API's stubs,
// and pbxd's states.
package link

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/codemodify/comms-pbx/pbxapi"
	client "goframework.io/app-plugin/client"
	"goframework.io/vfs"
	disk "goframework.io/vfs-source-disk"

	_ "goframework.io/app-spec/protocol/transport/tls"
	_ "goframework.io/app-spec/protocol/transport/websocket"
)

// DefaultAddress is pbxd's Unix socket on this machine: the machine's as
// root, the user's otherwise, as pbxd chooses its folders.
func DefaultAddress() (string, error) {
	places, err := disk.UserPlaces("comms-pbx")
	if os.Geteuid() == 0 {
		places, err = disk.ServicePlaces("comms-pbx")
	}
	if err != nil {
		return "", err
	}
	return "unix://" + filepath.ToSlash(filepath.Join(places.Runtime, pbxapi.SocketName)), nil
}

// Local says whether address is a Unix socket, where pbxd lets its
// machine's administrator in without signing in.
func Local(address string) bool { return strings.HasPrefix(address, "unix://") }

// PBX is a connection to pbxd and its APIs.
type PBX struct {
	Address    string
	Connection *client.Connection
	Auth       pbxapi.Auth
	System     pbxapi.System
	Tenants    pbxapi.Tenants
	Users      pbxapi.Users
	Audit      pbxapi.Audit
	Config     pbxapi.Config
	Live       pbxapi.Live
	Calls      pbxapi.Calls
}

// Options are how a UI connects.
type Options struct {
	Address, Name, Version, Token string
	// Changed is told, on a goroutine of the connection's, which of
	// pbxapi's states moved (TenantsState, UsersState, ...) and in which
	// tenants ("" the install's): at each connection what the client may
	// see, then after each change, a burst of them coming as one (R13).
	Changed func(state string, tenants []string)
	// Connected is told when the connection is made (true) and lost.
	Connected func(bool)
}

// Connect connects to pbxd and keeps connecting again whenever the
// connection is lost; it fails when the first connection cannot be made
// in time or is refused (a token no longer good).
func Connect(ctx context.Context, options Options) (*PBX, error) {
	parts := []client.Part{}
	if options.Changed != nil {
		parts = statesParts(options.Changed)
	}
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	connection, err := client.Connect(ctx, client.Options{
		Address: options.Address, Name: options.Name, Version: options.Version, Token: options.Token, Reconnect: true,
		Connected: func(ctx context.Context, _ *client.Connection) {
			if options.Connected != nil {
				options.Connected(true)
				<-ctx.Done()
				options.Connected(false)
			}
		},
	}, parts...)
	if err != nil {
		return nil, err
	}
	return &PBX{options.Address, connection, pbxapi.NewAuth(connection), pbxapi.NewSystem(connection), pbxapi.NewTenants(connection),
		pbxapi.NewUsers(connection), pbxapi.NewAudit(connection), pbxapi.NewConfig(connection), pbxapi.NewLive(connection), pbxapi.NewCalls(connection)}, nil
}

// statesParts take pbxapi's states for changed: each state's versions
// against those it had, telling the tenants whose version moved, came or
// went. The handlers take turns (the client's), so had needs no lock.
func statesParts(changed func(state string, tenants []string)) []client.Part {
	had := map[string]pbxapi.Versions{}
	parts := []client.Part{}
	for state := range pbxapi.States {
		parts = append(parts, client.OnState(state, func(_ context.Context, versions pbxapi.Versions) {
			before, ok := had[state]
			had[state] = versions
			if tenants := moved(before, versions); !ok || len(tenants) > 0 {
				changed(state, tenants)
			}
		}))
	}
	return parts
}

// moved are the tenants whose version differs between before and after,
// sorted: moved on, come or gone.
func moved(before, after pbxapi.Versions) []string {
	var tenants []string
	for tenant, version := range after {
		if v, was := before[tenant]; !was || v != version {
			tenants = append(tenants, tenant)
		}
	}
	for tenant := range before {
		if _, is := after[tenant]; !is {
			tenants = append(tenants, tenant)
		}
	}
	slices.Sort(tenants)
	return tenants
}

// Close ends the connection.
func (thisRef *PBX) Close() error { return thisRef.Connection.Close() }

// SignIn signs in at address, with a connection of its own, and returns
// the token, kept for the next run.
func SignIn(ctx context.Context, address, name, version, login, password string) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	connection, err := client.Connect(ctx, client.Options{Address: address, Name: name, Version: version})
	if err != nil {
		return "", err
	}
	defer connection.Close()
	host, _ := os.Hostname()
	signed, err := pbxapi.NewAuth(connection).SignIn(ctx, pbxapi.SignInInput{Login: login, Password: password, Client: name + " on " + host})
	if err != nil {
		return "", err
	}
	if err := SaveToken(address, signed.Token); err != nil {
		return signed.Token, err
	}
	return signed.Token, nil
}

var tokensLock sync.Mutex

func tokensFile() (string, error) {
	places, err := disk.UserPlaces("comms-pbx")
	if err != nil {
		return "", err
	}
	return filepath.Join(places.State, "tokens.json"), nil
}

func readTokens() (map[string]string, string, error) {
	path, err := tokensFile()
	if err != nil {
		return nil, "", err
	}
	tokens := map[string]string{}
	data, err := disk.ReadFile(path)
	if err == nil {
		json.Unmarshal(data, &tokens)
	} else if !errors.Is(err, vfs.ErrNotExist) {
		return nil, "", err
	}
	return tokens, path, nil
}

// Token is the token kept for address, "" without one.
func Token(address string) string {
	tokensLock.Lock()
	defer tokensLock.Unlock()
	tokens, _, err := readTokens()
	if err != nil {
		return ""
	}
	return tokens[address]
}

// SaveToken keeps token for address ("" forgets it), in a file only its
// user reads.
func SaveToken(address, token string) error {
	tokensLock.Lock()
	defer tokensLock.Unlock()
	tokens, path, err := readTokens()
	if err != nil {
		return err
	}
	if token == "" {
		delete(tokens, address)
	} else {
		tokens[address] = token
	}
	if err := disk.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	data, _ := json.MarshalIndent(tokens, "", "\t")
	// atomically (a temporary file synced, then renamed over), only its
	// user reading it (R32)
	return disk.WriteFile(path, data, vfs.Mode(0o600))
}

// Who says who me is, for a title: "alice@acme (admin)".
func Who(me pbxapi.Me) string {
	switch {
	case me.Local:
		return "the local administrator"
	case me.Tenant != nil:
		return me.User.Username + "@" + me.Tenant.Slug + " (" + me.Role + ")"
	case me.User != nil:
		return me.User.Username + " (" + me.Role + ")"
	}
	return me.Role
}

// Message is err as a person reads it: pbxd's answer without the API's
// name.
func Message(err error) string {
	text := err.Error()
	if i := strings.Index(text, "pbxapi."); i >= 0 {
		if j := strings.Index(text[i:], ": "); j >= 0 {
			return text[i+j+2:]
		}
	}
	return text
}
