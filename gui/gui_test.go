package main

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/codemodify/comms-pbx/internal/service"
	"github.com/codemodify/comms-pbx/internal/store"
	"github.com/codemodify/comms-pbx/pbxapi"
	client "goframework.io/app-plugin/client"
	"goframework.io/app-spec/kit/clienthost"
	"goframework.io/app-spec/protocol"
	ui "goframework.io/desktop-ui"
	widgets "goframework.io/desktop-ui-widgets"
	"goframework.io/desktop-ui/platform"
)

// pbxd runs a pbxd in this process with examples/office.json loaded for
// tenant acme, and returns its Unix socket's address.
func pbxd(t *testing.T) string {
	t.Helper()
	ctx := context.Background()
	folder, err := os.MkdirTemp("", "pbx") // short: a socket's path has at most 108 bytes
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(folder) })
	db, err := store.Open(ctx, filepath.Join(folder, "pbx.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	pbx := service.New(db, "test")
	socket := "unix://" + filepath.Join(folder, "pbxd.sock")
	clients := clienthost.NewClients(clienthost.ClientsConfig{Listen: []string{socket}, LocalSockets: true, Admit: pbx.Admit, Connected: pbx.Connected},
		protocol.Implement[pbxapi.Auth](pbx.Auth(), pbxapi.Version),
		protocol.Implement[pbxapi.System](pbx.System(), pbxapi.Version),
		protocol.Implement[pbxapi.Tenants](pbx.Tenants(), pbxapi.Version),
		protocol.Implement[pbxapi.Users](pbx.Users(), pbxapi.Version),
		protocol.Implement[pbxapi.Audit](pbx.Audit(), pbxapi.Version),
		protocol.Implement[pbxapi.Config](pbx.Config(), pbxapi.Version),
		protocol.Implement[pbxapi.Live](pbx.Live(), pbxapi.Version),
		protocol.Implement[pbxapi.Calls](pbx.Calls(), pbxapi.Version))
	pbx.SetClients(clients)
	if err := clients.Start(ctx, protocol.Info{Name: "pbxd", Version: "test"}, nil); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { clients.Stop(context.Background()) })

	connection, err := client.Connect(ctx, client.Options{Address: socket, Name: "setup"})
	if err != nil {
		t.Fatal(err)
	}
	defer connection.Close()
	tenant, err := pbxapi.NewTenants(connection).Create(ctx, pbxapi.TenantInput{Slug: "acme", Name: "Acme Inc."})
	if err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile("../examples/office.json")
	if err != nil {
		t.Fatal(err)
	}
	var objects []pbxapi.Object
	if err := json.Unmarshal(data, &objects); err != nil {
		t.Fatal(err)
	}
	for i := range objects {
		objects[i].TenantID = tenant.ID
	}
	if _, err := pbxapi.NewConfig(connection).PutMany(ctx, objects); err != nil {
		t.Fatal(err)
	}
	return socket
}

// open shows pbx-gui offscreen, connected to address as its runs would.
func open(t *testing.T, address string) (*ui.Application, *gui) {
	t.Helper()
	// tokens kept apart from the user's: a home of the test's own (UserPlaces
	// keeps them in ~/.data/comms-pbx; the XDG variables move nothing)
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	application := ui.New(ui.Options{Headless: true, Scale: 1, DisableLookWatch: true})
	window, err := application.NewWindow(platform.WindowOptions{Title: "comms-pbx", Width: 1200, Height: 760, Headless: true})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(window.Close)
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	g := &gui{app: application, window: window, ctx: ctx, address: address, status: newStatus()}
	g.setBody(nil)
	go g.connect("")
	return application, g
}

func wait(t *testing.T, application *ui.Application, what string, condition func() bool) {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for !condition() {
		if time.Now().After(deadline) {
			t.Fatalf("%s did not come true", what)
		}
		application.PumpOnce()
		time.Sleep(5 * time.Millisecond)
	}
	application.PumpOnce()
}

func TestLocalAdministratorTracesAndEdits(t *testing.T) {
	application, g := open(t, pbxd(t))
	wait(t, application, "the pages", func() bool { return g.tabs != nil })
	titles := []string{}
	for _, p := range g.pages {
		titles = append(titles, p.title)
	}
	if strings.Join(titles, ",") != "PBX,Check,Trace,Users,Calls,Voicemail,Phones,Trunks,Audit,Tenants" {
		t.Fatalf("pages %v", titles)
	}
	objects := g.pages[0].impl.(*objectsPage)
	wait(t, application, "acme's extensions", func() bool { return objects.table.RowCount == 3 })
	if objects.shown[0].Number != "200" || objects.table.CellText(2, 1) != "Bob" {
		t.Fatalf("extensions %q, %q", objects.shown[0].Number, objects.table.CellText(2, 1))
	}

	// Trace: Christmas, a call to the main number
	g.tabs.Select(2)
	trace := g.pages[2].impl.(*tracePage)
	trace.to.SetText("+12125550100")
	trace.at.SetText("2026-12-25 10:00")
	trace.run()
	wait(t, application, "the trace", func() bool { return trace.trace.End != "" })
	if trace.trace.End != "voicemail" || trace.result.Text != "→ voicemail" || trace.table.RowCount != 6 {
		t.Fatalf("trace %+v, shown %q", trace.trace, trace.result.Text)
	}

	// an edit as the editor saves it, and the page following pbxd's event
	g.tabs.Select(0)
	extensions := objects.shown
	bob := extensions[2]
	bob.Name = "Robert"
	if _, err := g.pbx.Config.Put(g.ctx, bob); err != nil {
		t.Fatal(err)
	}
	wait(t, application, "the change shown", func() bool { return objects.table.CellText(2, 1) == "Robert" })

	// Tenants: the numbers and phones the office's import took
	index := slices.Index(titles, "Tenants")
	g.tabs.Select(index)
	tenants := g.pages[index].impl.(*widgets.TableView)
	want := "+12125550100..1 (2 DIDs); 805ec0123456, 805ec0123457 (2 MACs)"
	wait(t, application, "acme's numbers", func() bool { return tenants.RowCount == 1 && tenants.CellText(0, 2) == want })
}
