// Command pbxctl drives pbxd from a shell: the first administrator's
// bootstrap, scripts and tests. It is a pbxapi client like the UIs.
//
//	pbxctl tenants add --slug acme --name "Acme Inc."      on pbxd's machine: the local administrator
//	pbxctl users add --login admin --role provider         a provider, to sign in from elsewhere
//	pbxctl users add --login alice@acme --role admin
//	pbxctl --daemon wss://pbx.example.com:7444/clients signin --login alice@acme
//	PBX_TOKEN=… pbxctl --daemon wss://… users list --tenant acme
//
// Passwords are read from the terminal without echo, or a line of standard
// input when it is not a terminal. --json writes results as JSON.
package main

import (
	"bufio"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/codemodify/comms-pbx/internal/link"
	"github.com/codemodify/comms-pbx/pbxapi"
	client "goframework.io/app-plugin/client"
	"goframework.io/app-spec/protocol"
	"goframework.io/cliflags"
	"goframework.io/terminal"
	disk "goframework.io/vfs-source-disk"

	_ "goframework.io/app-spec/protocol/transport/tls"
	_ "goframework.io/app-spec/protocol/transport/websocket"
)

// Version is pbxctl's version.
const Version = "0.1.0"

type globals struct {
	Daemon string `flagName:"daemon" flagDescription:"pbxd's address: its Unix socket on this machine by default, or wss://host:7444/clients"`
	Token  string `flagName:"token" flagEnv:"PBX_TOKEN" flagDescription:"a session's token (pbxctl signin); none on pbxd's Unix socket"`
	JSON   bool   `flagName:"json" flagDescription:"write results as JSON"`
}

type loginFlags struct {
	Login string `flagName:"login" flagRequired:"true" flagDescription:"alice@acme, or admin for a provider"`
}

type tenantFlags struct {
	Slug string `flagName:"slug" flagRequired:"true" flagDescription:"the tenant's short name"`
}

type tenantAddFlags struct {
	Slug string `flagName:"slug" flagRequired:"true" flagDescription:"the tenant's short name: lowercase letters, digits, dashes"`
	Name string `flagName:"name" flagRequired:"true" flagDescription:"the tenant's name"`
}

type tenantSetFlags struct {
	Slug     string  `flagName:"slug" flagRequired:"true" flagDescription:"the tenant's short name"`
	Name     *string `flagName:"name" flagDescription:"a new name"`
	Disabled *bool   `flagName:"disabled" flagDescription:"true stops its users and calls"`
}

type assignmentsFlags struct {
	Tenant string `flagName:"tenant" flagDescription:"the tenant's slug; every tenant's for providers without one"`
}

type assignFlags struct {
	Tenant string `flagName:"tenant" flagRequired:"true" flagDescription:"the tenant's slug"`
	DID    string `flagName:"did" flagDescription:"DIDs: +12125550100,+12125550120 or a block +12125550100..199"`
	MAC    string `flagName:"mac" flagDescription:"desk phones' MACs: 0004f2aabbcc,0004f2aabbcd"`
}

type unassignFlags struct {
	DID string `flagName:"did" flagDescription:"DIDs: +12125550100,+12125550120 or a block +12125550100..199"`
	MAC string `flagName:"mac" flagDescription:"desk phones' MACs: 0004f2aabbcc,0004f2aabbcd"`
}

type usersListFlags struct {
	Tenant string `flagName:"tenant" flagDescription:"the tenant's slug; the providers without one"`
}

type userAddFlags struct {
	Login string `flagName:"login" flagRequired:"true" flagDescription:"alice@acme, or admin for a provider"`
	Role  string `flagName:"role" flagDefault:"user" flagDescription:"provider, admin, operator or user"`
	Name  string `flagName:"name" flagDescription:"display name"`
	Email string `flagName:"email" flagDescription:"e-mail address"`
}

type userSetFlags struct {
	Login    string  `flagName:"login" flagRequired:"true" flagDescription:"alice@acme, or admin for a provider"`
	Role     *string `flagName:"role" flagDescription:"provider, admin, operator or user"`
	Name     *string `flagName:"name" flagDescription:"display name"`
	Email    *string `flagName:"email" flagDescription:"e-mail address"`
	Disabled *bool   `flagName:"disabled" flagDescription:"true stops them signing in"`
}

type objectsListFlags struct {
	Tenant string `flagName:"tenant" flagDescription:"the tenant's slug; yours by default"`
	Kind   string `flagName:"kind" flagDescription:"extension, device, trunk, did, inbound, outbound, ringgroup, ivr, ..."`
}

type idFlags struct {
	ID string `flagName:"id" flagRequired:"true" flagDescription:"the object's ID"`
}

type objectPutFlags struct {
	Tenant string `flagName:"tenant" flagDescription:"the tenant's slug, for objects without tenantId; yours by default"`
}

type checkFlags struct {
	Tenant string `flagName:"tenant" flagDescription:"the tenant's slug; yours by default"`
}

type traceFlags struct {
	Tenant    string `flagName:"tenant" flagDescription:"the tenant's slug; yours by default"`
	To        string `flagName:"to" flagRequired:"true" flagDescription:"the number called: a DID (+15550100), or what an extension dials"`
	From      string `flagName:"from" flagDescription:"the caller's number, for an inbound call"`
	Extension string `flagName:"extension" flagDescription:"the calling extension's number, for an internal or outbound call"`
	At        string `flagName:"at" flagDescription:"when, RFC 3339 (2026-12-24T10:00:00-05:00); now by default"`
	Digits    string `flagName:"digits" flagDescription:"what the caller presses at IVRs, in order, comma-separated: 1,201"`
	Answer    bool   `flagName:"answer" flagDescription:"rung phones answer; nobody does otherwise"`
}

type callsFlags struct {
	Tenant string `flagName:"tenant" flagDescription:"the tenant's slug; yours by default"`
	ID     string `flagName:"id" flagDescription:"one call, with its steps"`
	Limit  int    `flagName:"limit" flagDefault:"50" flagDescription:"how many calls, newest first"`
}

type addressFlags struct {
	Address string `flagName:"address" flagRequired:"true" flagDescription:"the banned address"`
}

type auditFlags struct {
	Tenant string `flagName:"tenant" flagDescription:"the tenant's slug; everything a provider may see without one"`
	Limit  int    `flagName:"limit" flagDefault:"50" flagDescription:"how many entries, newest first"`
}

func main() {
	width := 0
	if size, err := terminal.SizeOf(os.Stdout); err == nil {
		width = size.Columns
	}
	if err := cliflags.Execute(command, cliflags.HelpWidth(width)); err != nil {
		// pbxd's answers without the API's path: "not allowed", not
		// "github.com/…/pbxapi.Tenants.Create: not allowed"
		var remote *protocol.RemoteError
		if errors.As(err, &remote) {
			err = errors.New(remote.Message)
		}
		fmt.Fprintln(os.Stderr, "pbxctl:", err)
		os.Exit(1)
	}
}

func command() (*cliflags.Command, error) {
	root := &cliflags.Command{Name: "pbxctl", Description: "drive pbxd from a shell", Flags: &globals{}}
	tenants := &cliflags.Command{Name: "tenants", Description: "the companies the install serves"}
	users := &cliflags.Command{Name: "users", Description: "the people who sign in"}
	objects := &cliflags.Command{Name: "objects", Description: "the PBX: extensions, devices, trunks, routes, IVRs, ..."}
	steps := []error{
		root.AddCommand(
			&cliflags.Command{Name: "info", Description: "pbxd's version and counts", Handler: run(info)},
			&cliflags.Command{Name: "me", Description: "who you are to pbxd", Handler: run(me)},
			&cliflags.Command{Name: "signin", Description: "sign in and print a token for PBX_TOKEN", Flags: &loginFlags{}, Handler: run(signIn)},
			&cliflags.Command{Name: "signout", Description: "end the session of --token", Handler: run(signOut)},
			&cliflags.Command{Name: "passwd", Description: "change your own password", Handler: run(changePassword)},
			&cliflags.Command{Name: "audit", Description: "the log of changes", Flags: &auditFlags{}, Handler: run(audit)},
			&cliflags.Command{Name: "check", Description: "what is wrong or odd in a tenant's call flow", Flags: &checkFlags{}, Handler: run(check)},
			&cliflags.Command{Name: "trace", Description: "what a call would do, step by step", Flags: &traceFlags{}, Handler: run(trace)},
			&cliflags.Command{Name: "registrations", Description: "where a tenant's devices are registered", Flags: &checkFlags{}, Handler: run(registrations)},
			&cliflags.Command{Name: "trunks", Description: "how a tenant's trunks stand: registered, failed, ready", Flags: &checkFlags{}, Handler: run(trunks)},
			&cliflags.Command{Name: "calls", Description: "the call records, or one call's steps", Flags: &callsFlags{}, Handler: run(calls)},
			&cliflags.Command{Name: "bans", Description: "the sources banned for failing to authenticate", Handler: run(bans)},
			&cliflags.Command{Name: "unban", Description: "lift a ban", Flags: &addressFlags{}, Handler: run(unban)},
			tenants, users, objects),
		objects.AddCommand(
			&cliflags.Command{Name: "list", Description: "a tenant's objects", Flags: &objectsListFlags{}, Handler: run(objectsList)},
			&cliflags.Command{Name: "get", Description: "an object, as JSON", Flags: &idFlags{}, Handler: run(objectsGet)},
			&cliflags.Command{Name: "put", Description: "create or replace objects: JSON from standard input, one object or an array", Flags: &objectPutFlags{}, Handler: run(objectsPut)},
			&cliflags.Command{Name: "delete", Description: "delete an object nothing points at", Flags: &idFlags{}, Handler: run(objectsDelete)},
			&cliflags.Command{Name: "usedby", Description: "the objects pointing at one", Flags: &idFlags{}, Handler: run(objectsUsedBy)}),
		tenants.AddCommand(
			&cliflags.Command{Name: "list", Description: "every tenant you may see", Handler: run(tenantsList)},
			&cliflags.Command{Name: "add", Description: "add a tenant", Flags: &tenantAddFlags{}, Handler: run(tenantsAdd)},
			&cliflags.Command{Name: "set", Description: "rename, disable or enable a tenant", Flags: &tenantSetFlags{}, Handler: run(tenantsSet)},
			&cliflags.Command{Name: "delete", Description: "delete a tenant and everything it owns", Flags: &tenantFlags{}, Handler: run(tenantsDelete)},
			&cliflags.Command{Name: "assignments", Description: "the DIDs and MACs assigned to a tenant", Flags: &assignmentsFlags{}, Handler: run(tenantsAssignments)},
			&cliflags.Command{Name: "assign", Description: "assign DIDs and MACs to a tenant", Flags: &assignFlags{}, Handler: run(tenantsAssign)},
			&cliflags.Command{Name: "unassign", Description: "take DIDs and MACs back from their tenant", Flags: &unassignFlags{}, Handler: run(tenantsUnassign)}),
		users.AddCommand(
			&cliflags.Command{Name: "list", Description: "a tenant's users, or the providers", Flags: &usersListFlags{}, Handler: run(usersList)},
			&cliflags.Command{Name: "add", Description: "add a user; their password is asked for", Flags: &userAddFlags{}, Handler: run(usersAdd)},
			&cliflags.Command{Name: "set", Description: "change a user's role, name, e-mail or whether they are disabled", Flags: &userSetFlags{}, Handler: run(usersSet)},
			&cliflags.Command{Name: "passwd", Description: "set a user's password and end their sessions", Flags: &loginFlags{}, Handler: run(usersPassword)},
			&cliflags.Command{Name: "delete", Description: "delete a user", Flags: &loginFlags{}, Handler: run(usersDelete)}),
	}
	return root, errors.Join(steps...)
}

// ctl is a command's connection to pbxd.
type ctl struct {
	ctx     context.Context
	globals *globals
	auth    pbxapi.Auth
	system  pbxapi.System
	tenants pbxapi.Tenants
	users   pbxapi.Users
	audit   pbxapi.Audit
	config  pbxapi.Config
	live    pbxapi.Live
	calls   pbxapi.Calls
}

func run(handler func(*ctl, *cliflags.Invocation) error) func(*cliflags.Invocation) error {
	return func(invocation *cliflags.Invocation) error {
		globals := invocation.Globals.(*globals)
		address := globals.Daemon
		if address == "" {
			var err error
			if address, err = defaultAddress(); err != nil {
				return err
			}
		}
		ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
		defer cancel()
		connection, err := client.Connect(ctx, client.Options{Address: address, Name: "pbxctl", Version: Version, Token: globals.Token})
		if err != nil {
			return fmt.Errorf("connecting to pbxd at %s: %w", address, err)
		}
		defer connection.Close()
		return handler(&ctl{ctx, globals, pbxapi.NewAuth(connection), pbxapi.NewSystem(connection),
			pbxapi.NewTenants(connection), pbxapi.NewUsers(connection), pbxapi.NewAudit(connection), pbxapi.NewConfig(connection), pbxapi.NewLive(connection), pbxapi.NewCalls(connection)}, invocation)
	}
}

// defaultAddress is pbxd's Unix socket: the machine's as root, the user's
// otherwise, as pbxd chooses its folders.
func defaultAddress() (string, error) {
	places, err := disk.UserPlaces("comms-pbx")
	if os.Geteuid() == 0 {
		places, err = disk.ServicePlaces("comms-pbx")
	}
	if err != nil {
		return "", err
	}
	return "unix://" + filepath.ToSlash(filepath.Join(places.Runtime, pbxapi.SocketName)), nil
}

// show writes value as JSON with --json, else as text.
func (thisRef *ctl) show(value any, text func(*tabwriter.Writer)) error {
	if thisRef.globals.JSON {
		encoder := json.NewEncoder(os.Stdout)
		encoder.SetIndent("", "  ")
		return encoder.Encode(value)
	}
	writer := tabwriter.NewWriter(os.Stdout, 0, 4, 2, ' ', 0)
	text(writer)
	return writer.Flush()
}

// tenant finds a tenant by slug ("" is none: the providers).
func (thisRef *ctl) tenant(slug string) (pbxapi.Tenant, error) {
	if slug == "" {
		return pbxapi.Tenant{}, nil
	}
	tenants, err := thisRef.tenants.List(thisRef.ctx)
	if err != nil {
		return pbxapi.Tenant{}, err
	}
	for _, tenant := range tenants {
		if tenant.Slug == strings.ToLower(slug) {
			return tenant, nil
		}
	}
	return pbxapi.Tenant{}, fmt.Errorf("tenant %q: %w", slug, pbxapi.ErrNotFound)
}

// user finds a user by login.
func (thisRef *ctl) user(login string) (pbxapi.User, error) {
	username, slug, _ := strings.Cut(strings.ToLower(login), "@")
	tenant, err := thisRef.tenant(slug)
	if err != nil {
		return pbxapi.User{}, err
	}
	users, err := thisRef.users.List(thisRef.ctx, tenant.ID)
	if err != nil {
		return pbxapi.User{}, err
	}
	for _, user := range users {
		if user.Username == username {
			return user, nil
		}
	}
	return pbxapi.User{}, fmt.Errorf("user %q: %w", login, pbxapi.ErrNotFound)
}

// password asks for a password: twice, without echo, at a terminal; one
// line of standard input otherwise.
func password(prompt string, confirm bool) (string, error) {
	if !terminal.IsTerminal(os.Stdin) {
		line, err := bufio.NewReader(os.Stdin).ReadString('\n')
		if err != nil && line == "" {
			return "", fmt.Errorf("reading the password from standard input: %w", err)
		}
		return strings.TrimRight(line, "\r\n"), nil
	}
	read := func(prompt string) (string, error) {
		fmt.Fprint(os.Stderr, prompt)
		bytes, err := terminal.ReadPassword(os.Stdin)
		fmt.Fprintln(os.Stderr)
		return string(bytes), err
	}
	first, err := read(prompt)
	if err != nil || !confirm {
		return first, err
	}
	second, err := read("again: ")
	if err != nil {
		return "", err
	}
	if first != second {
		return "", errors.New("the passwords differ")
	}
	return first, nil
}

func info(thisRef *ctl, _ *cliflags.Invocation) error {
	info, err := thisRef.system.Info(thisRef.ctx)
	if err != nil {
		return err
	}
	return thisRef.show(info, func(w *tabwriter.Writer) {
		fmt.Fprintf(w, "version\t%s (API %s)\nstarted\t%s\ntenants\t%d\nusers\t%d\nclients\t%d\n",
			info.Version, info.API, info.Started.Local().Format(time.DateTime), info.Tenants, info.Users, info.Clients)
	})
}

func me(thisRef *ctl, _ *cliflags.Invocation) error {
	me, err := thisRef.auth.Me(thisRef.ctx)
	if err != nil {
		return err
	}
	return thisRef.show(me, func(w *tabwriter.Writer) {
		switch {
		case me.Local:
			fmt.Fprintf(w, "the local administrator (%s)\n", me.Role)
		case me.Tenant != nil:
			fmt.Fprintf(w, "%s@%s\t%s\t%s\n", me.User.Username, me.Tenant.Slug, me.Role, me.Tenant.Name)
		default:
			fmt.Fprintf(w, "%s\t%s\n", me.User.Username, me.Role)
		}
	})
}

func signIn(thisRef *ctl, invocation *cliflags.Invocation) error {
	flags := invocation.Flags.(*loginFlags)
	secret, err := password("password: ", false)
	if err != nil {
		return err
	}
	host, _ := os.Hostname()
	signed, err := thisRef.auth.SignIn(thisRef.ctx, pbxapi.SignInInput{Login: flags.Login, Password: secret, Client: "pbxctl on " + host})
	if err != nil {
		return err
	}
	return thisRef.show(signed, func(w *tabwriter.Writer) { fmt.Fprintln(w, signed.Token) })
}

func signOut(thisRef *ctl, _ *cliflags.Invocation) error {
	return thisRef.auth.SignOut(thisRef.ctx)
}

func changePassword(thisRef *ctl, _ *cliflags.Invocation) error {
	old, err := password("current password: ", false)
	if err != nil {
		return err
	}
	fresh, err := password("new password: ", true)
	if err != nil {
		return err
	}
	return thisRef.auth.ChangePassword(thisRef.ctx, pbxapi.ChangePasswordInput{Old: old, New: fresh})
}

func audit(thisRef *ctl, invocation *cliflags.Invocation) error {
	flags := invocation.Flags.(*auditFlags)
	tenant, err := thisRef.tenant(flags.Tenant)
	if err != nil {
		return err
	}
	entries, err := thisRef.audit.List(thisRef.ctx, pbxapi.AuditQuery{TenantID: tenant.ID, Limit: flags.Limit})
	if err != nil {
		return err
	}
	return thisRef.show(entries, func(w *tabwriter.Writer) {
		for _, entry := range entries {
			fmt.Fprintf(w, "%s\t%s\t%s\t%s\t%s\n", entry.At.Local().Format(time.DateTime), entry.Actor, entry.Action, entry.Object, entry.Detail)
		}
	})
}

func tenantsList(thisRef *ctl, _ *cliflags.Invocation) error {
	tenants, err := thisRef.tenants.List(thisRef.ctx)
	if err != nil {
		return err
	}
	return thisRef.show(tenants, func(w *tabwriter.Writer) {
		for _, tenant := range tenants {
			state := ""
			if tenant.Disabled {
				state = "disabled"
			}
			fmt.Fprintf(w, "%s\t%s\t%s\n", tenant.Slug, tenant.Name, state)
		}
	})
}

func tenantsAdd(thisRef *ctl, invocation *cliflags.Invocation) error {
	flags := invocation.Flags.(*tenantAddFlags)
	tenant, err := thisRef.tenants.Create(thisRef.ctx, pbxapi.TenantInput{Slug: flags.Slug, Name: flags.Name})
	if err != nil {
		return err
	}
	return thisRef.show(tenant, func(w *tabwriter.Writer) { fmt.Fprintf(w, "added %s\n", tenant.Slug) })
}

func tenantsSet(thisRef *ctl, invocation *cliflags.Invocation) error {
	flags := invocation.Flags.(*tenantSetFlags)
	tenant, err := thisRef.tenant(flags.Slug)
	if err != nil {
		return err
	}
	if flags.Name != nil {
		tenant.Name = *flags.Name
	}
	if flags.Disabled != nil {
		tenant.Disabled = *flags.Disabled
	}
	tenant, err = thisRef.tenants.Update(thisRef.ctx, tenant)
	if err != nil {
		return err
	}
	return thisRef.show(tenant, func(w *tabwriter.Writer) { fmt.Fprintf(w, "changed %s\n", tenant.Slug) })
}

func tenantsDelete(thisRef *ctl, invocation *cliflags.Invocation) error {
	tenant, err := thisRef.tenant(invocation.Flags.(*tenantFlags).Slug)
	if err != nil {
		return err
	}
	return thisRef.tenants.Delete(thisRef.ctx, tenant.ID)
}

func tenantsAssignments(thisRef *ctl, invocation *cliflags.Invocation) error {
	tenant, err := thisRef.tenant(invocation.Flags.(*assignmentsFlags).Tenant)
	if err != nil {
		return err
	}
	assignments, err := thisRef.tenants.Assignments(thisRef.ctx, tenant.ID)
	if err != nil {
		return err
	}
	slugs := map[string]string{}
	if tenants, err := thisRef.tenants.List(thisRef.ctx); err == nil {
		for _, tenant := range tenants {
			slugs[tenant.ID] = tenant.Slug
		}
	}
	return thisRef.show(assignments, func(w *tabwriter.Writer) {
		for _, a := range assignments {
			fmt.Fprintf(w, "%s\t%s\t%s\n", a.Kind, a.Key, cmp.Or(slugs[a.TenantID], a.TenantID))
		}
	})
}

// assignInputs are --did's and --mac's keys, as inputs for tenantID.
func assignInputs(tenantID, dids, macs string) []pbxapi.AssignInput {
	var inputs []pbxapi.AssignInput
	if dids != "" {
		inputs = append(inputs, pbxapi.AssignInput{TenantID: tenantID, Kind: pbxapi.AssignDID, Keys: strings.Split(dids, ",")})
	}
	if macs != "" {
		inputs = append(inputs, pbxapi.AssignInput{TenantID: tenantID, Kind: pbxapi.AssignMAC, Keys: strings.Split(macs, ",")})
	}
	return inputs
}

func tenantsAssign(thisRef *ctl, invocation *cliflags.Invocation) error {
	flags := invocation.Flags.(*assignFlags)
	tenant, err := thisRef.tenant(flags.Tenant)
	if err != nil {
		return err
	}
	inputs := assignInputs(tenant.ID, flags.DID, flags.MAC)
	if len(inputs) == 0 {
		return errors.New("--did or --mac")
	}
	var assignments []pbxapi.Assignment
	for _, in := range inputs {
		if assignments, err = thisRef.tenants.Assign(thisRef.ctx, in); err != nil {
			return err
		}
	}
	return thisRef.show(assignments, func(w *tabwriter.Writer) {
		fmt.Fprintf(w, "%s has %d assigned\n", tenant.Slug, len(assignments))
	})
}

func tenantsUnassign(thisRef *ctl, invocation *cliflags.Invocation) error {
	flags := invocation.Flags.(*unassignFlags)
	inputs := assignInputs("", flags.DID, flags.MAC)
	if len(inputs) == 0 {
		return errors.New("--did or --mac")
	}
	for _, in := range inputs {
		if err := thisRef.tenants.Unassign(thisRef.ctx, in); err != nil {
			return err
		}
	}
	return nil
}

func usersList(thisRef *ctl, invocation *cliflags.Invocation) error {
	tenant, err := thisRef.tenant(invocation.Flags.(*usersListFlags).Tenant)
	if err != nil {
		return err
	}
	users, err := thisRef.users.List(thisRef.ctx, tenant.ID)
	if err != nil {
		return err
	}
	return thisRef.show(users, func(w *tabwriter.Writer) {
		for _, user := range users {
			state := ""
			if user.Disabled {
				state = "disabled"
			}
			fmt.Fprintf(w, "%s\t%s\t%s\t%s\t%s\n", user.Username, user.Role, user.DisplayName, user.Email, state)
		}
	})
}

func usersAdd(thisRef *ctl, invocation *cliflags.Invocation) error {
	flags := invocation.Flags.(*userAddFlags)
	username, slug, _ := strings.Cut(flags.Login, "@")
	tenant, err := thisRef.tenant(slug)
	if err != nil {
		return err
	}
	secret, err := password(flags.Login+"'s password: ", true)
	if err != nil {
		return err
	}
	user, err := thisRef.users.Create(thisRef.ctx, pbxapi.UserInput{TenantID: tenant.ID, Username: username,
		DisplayName: flags.Name, Email: flags.Email, Role: flags.Role, Password: secret})
	if err != nil {
		return err
	}
	return thisRef.show(user, func(w *tabwriter.Writer) { fmt.Fprintf(w, "added %s (%s)\n", flags.Login, user.Role) })
}

func usersSet(thisRef *ctl, invocation *cliflags.Invocation) error {
	flags := invocation.Flags.(*userSetFlags)
	user, err := thisRef.user(flags.Login)
	if err != nil {
		return err
	}
	if flags.Role != nil {
		user.Role = *flags.Role
	}
	if flags.Name != nil {
		user.DisplayName = *flags.Name
	}
	if flags.Email != nil {
		user.Email = *flags.Email
	}
	if flags.Disabled != nil {
		user.Disabled = *flags.Disabled
	}
	user, err = thisRef.users.Update(thisRef.ctx, user)
	if err != nil {
		return err
	}
	return thisRef.show(user, func(w *tabwriter.Writer) { fmt.Fprintf(w, "changed %s\n", flags.Login) })
}

func usersPassword(thisRef *ctl, invocation *cliflags.Invocation) error {
	flags := invocation.Flags.(*loginFlags)
	user, err := thisRef.user(flags.Login)
	if err != nil {
		return err
	}
	secret, err := password(flags.Login+"'s new password: ", true)
	if err != nil {
		return err
	}
	return thisRef.users.SetPassword(thisRef.ctx, pbxapi.PasswordInput{UserID: user.ID, Password: secret})
}

func usersDelete(thisRef *ctl, invocation *cliflags.Invocation) error {
	user, err := thisRef.user(invocation.Flags.(*loginFlags).Login)
	if err != nil {
		return err
	}
	return thisRef.users.Delete(thisRef.ctx, user.ID)
}

func objectsList(thisRef *ctl, invocation *cliflags.Invocation) error {
	flags := invocation.Flags.(*objectsListFlags)
	tenant, err := thisRef.tenant(flags.Tenant)
	if err != nil {
		return err
	}
	objects, err := thisRef.config.List(thisRef.ctx, pbxapi.ObjectQuery{TenantID: tenant.ID, Kind: flags.Kind})
	if err != nil {
		return err
	}
	return thisRef.show(objects, func(w *tabwriter.Writer) {
		for _, o := range objects {
			state := ""
			if o.Disabled {
				state = "disabled"
			}
			fmt.Fprintf(w, "%s\t%s\t%s\t%s\t%s\n", o.ID, o.Kind, o.Number, o.Name, state)
		}
	})
}

func objectsGet(thisRef *ctl, invocation *cliflags.Invocation) error {
	o, err := thisRef.config.Get(thisRef.ctx, invocation.Flags.(*idFlags).ID)
	if err != nil {
		return err
	}
	thisRef.globals.JSON = true
	return thisRef.show(o, nil)
}

func objectsPut(thisRef *ctl, invocation *cliflags.Invocation) error {
	flags := invocation.Flags.(*objectPutFlags)
	tenant, err := thisRef.tenant(flags.Tenant)
	if err != nil {
		return err
	}
	decoder := json.NewDecoder(os.Stdin)
	decoder.DisallowUnknownFields()
	var raw json.RawMessage
	if err := decoder.Decode(&raw); err != nil {
		return fmt.Errorf("reading objects from standard input: %w", err)
	}
	var objects []pbxapi.Object
	if strings.HasPrefix(strings.TrimSpace(string(raw)), "[") {
		err = json.Unmarshal(raw, &objects)
	} else {
		var o pbxapi.Object
		err = json.Unmarshal(raw, &o)
		objects = []pbxapi.Object{o}
	}
	if err != nil {
		return fmt.Errorf("reading objects from standard input: %w", err)
	}
	for i := range objects {
		if objects[i].TenantID == "" {
			objects[i].TenantID = tenant.ID
		}
	}
	// all at once: objects may point at each other, and a failure leaves
	// nothing half made
	put, err := thisRef.config.PutMany(thisRef.ctx, objects)
	if err != nil {
		return err
	}
	return thisRef.show(put, func(w *tabwriter.Writer) {
		for _, o := range put {
			fmt.Fprintf(w, "%s\t%s\t%s\t%s\n", o.ID, o.Kind, o.Number, o.Name)
		}
	})
}

func objectsDelete(thisRef *ctl, invocation *cliflags.Invocation) error {
	return thisRef.config.Delete(thisRef.ctx, invocation.Flags.(*idFlags).ID)
}

func objectsUsedBy(thisRef *ctl, invocation *cliflags.Invocation) error {
	objects, err := thisRef.config.UsedBy(thisRef.ctx, invocation.Flags.(*idFlags).ID)
	if err != nil {
		return err
	}
	return thisRef.show(objects, func(w *tabwriter.Writer) {
		for _, o := range objects {
			fmt.Fprintf(w, "%s\t%s\t%s\n", o.ID, o.Kind, o.Name)
		}
	})
}

func check(thisRef *ctl, invocation *cliflags.Invocation) error {
	tenant, err := thisRef.tenant(invocation.Flags.(*checkFlags).Tenant)
	if err != nil {
		return err
	}
	problems, err := thisRef.config.Check(thisRef.ctx, tenant.ID)
	if err != nil {
		return err
	}
	return thisRef.show(problems, func(w *tabwriter.Writer) {
		if len(problems) == 0 {
			fmt.Fprintln(w, "no problems")
		}
		for _, problem := range problems {
			fmt.Fprintf(w, "%s\t%s\n", problem.Severity, problem.Message)
		}
	})
}

func trace(thisRef *ctl, invocation *cliflags.Invocation) error {
	flags := invocation.Flags.(*traceFlags)
	tenant, err := thisRef.tenant(flags.Tenant)
	if err != nil {
		return err
	}
	in := pbxapi.TraceInput{TenantID: tenant.ID, To: flags.To, From: flags.From, Answer: flags.Answer}
	if flags.At != "" {
		if in.At, err = time.Parse(time.RFC3339, flags.At); err != nil {
			return fmt.Errorf("--at: %w", err)
		}
	}
	if flags.Digits != "" {
		in.Digits = strings.Split(flags.Digits, ",")
	}
	if flags.Extension != "" {
		extensions, err := thisRef.config.List(thisRef.ctx, pbxapi.ObjectQuery{TenantID: tenant.ID, Kind: pbxapi.KindExtension})
		if err != nil {
			return err
		}
		for _, o := range extensions {
			if o.Number == flags.Extension {
				in.ExtensionID = o.ID
			}
		}
		if in.ExtensionID == "" {
			return fmt.Errorf("extension %s: %w", flags.Extension, pbxapi.ErrNotFound)
		}
	}
	result, err := thisRef.config.Trace(thisRef.ctx, in)
	if err != nil {
		return err
	}
	return thisRef.show(result, func(w *tabwriter.Writer) {
		for i, step := range result.Steps {
			fmt.Fprintf(w, "%d\t%s\t%s\t%s\n", i+1, step.Kind, step.Name, step.Detail)
		}
		fmt.Fprintf(w, "\t\t\t→ %s\n", result.End)
	})
}

func registrations(thisRef *ctl, invocation *cliflags.Invocation) error {
	tenant, err := thisRef.tenant(invocation.Flags.(*checkFlags).Tenant)
	if err != nil {
		return err
	}
	list, err := thisRef.live.Registrations(thisRef.ctx, tenant.ID)
	if err != nil {
		return err
	}
	return thisRef.show(list, func(w *tabwriter.Writer) {
		if len(list) == 0 {
			fmt.Fprintln(w, "no device is registered")
		}
		for _, r := range list {
			fmt.Fprintf(w, "%s\t%s\t%s/%s\t%s\t%s\tuntil %s\n", r.DeviceID, r.Contact, r.Source, r.Transport, r.UserAgent, cmp.Or(link.Reach(r), "-"), r.Expires.Local().Format(time.TimeOnly))
		}
	})
}

func trunks(thisRef *ctl, invocation *cliflags.Invocation) error {
	tenant, err := thisRef.tenant(invocation.Flags.(*checkFlags).Tenant)
	if err != nil {
		return err
	}
	list, err := thisRef.live.Trunks(thisRef.ctx, tenant.ID)
	if err != nil {
		return err
	}
	return thisRef.show(list, func(w *tabwriter.Writer) {
		if len(list) == 0 {
			fmt.Fprintln(w, "no trunk is enabled")
		}
		for _, s := range list {
			fmt.Fprintf(w, "%s\t%s\t%s\t%s\n", s.TrunkID, s.State, s.Detail, strings.Join(s.Addresses, ", "))
		}
	})
}

func bans(thisRef *ctl, _ *cliflags.Invocation) error {
	list, err := thisRef.live.Bans(thisRef.ctx)
	if err != nil {
		return err
	}
	return thisRef.show(list, func(w *tabwriter.Writer) {
		if len(list) == 0 {
			fmt.Fprintln(w, "no source is banned")
		}
		for _, b := range list {
			fmt.Fprintf(w, "%s\tuntil %s\t%s\t(ban %d today)\n", b.Address, b.Until.Local().Format(time.DateTime), b.Reason, b.Count)
		}
	})
}

func unban(thisRef *ctl, invocation *cliflags.Invocation) error {
	return thisRef.live.Unban(thisRef.ctx, invocation.Flags.(*addressFlags).Address)
}

func calls(thisRef *ctl, invocation *cliflags.Invocation) error {
	flags := invocation.Flags.(*callsFlags)
	if flags.ID != "" {
		call, err := thisRef.calls.Get(thisRef.ctx, flags.ID)
		if err != nil {
			return err
		}
		return thisRef.show(call, func(w *tabwriter.Writer) {
			fmt.Fprintf(w, "%s → %s\t%s\t%s\n", call.From, call.To, call.Started.Local().Format(time.DateTime), call.End)
			for _, e := range call.Events {
				fmt.Fprintf(w, "%s\t%s\t%s\t%s\n", e.At.Local().Format("15:04:05.000"), e.Kind, e.Name, e.Detail)
			}
		})
	}
	tenant, err := thisRef.tenant(flags.Tenant)
	if err != nil {
		return err
	}
	list, err := thisRef.calls.List(thisRef.ctx, pbxapi.CallQuery{TenantID: tenant.ID, Limit: flags.Limit})
	if err != nil {
		return err
	}
	return thisRef.show(list, func(w *tabwriter.Writer) {
		if len(list) == 0 {
			fmt.Fprintln(w, "no calls yet")
		}
		for _, c := range list {
			length := ""
			if !c.Answered.IsZero() && !c.Ended.IsZero() {
				length = c.Ended.Sub(c.Answered).Round(time.Second).String()
			}
			fmt.Fprintf(w, "%s\t%s\t%s → %s\t%s\t%s\t%s\n", c.Started.Local().Format(time.DateTime), c.Direction, c.From, c.To, c.End, length, c.ID)
		}
	})
}
