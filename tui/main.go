// Command pbx-tui is comms-pbx's terminal UI, on goframework's terminal-ui:
// the PBX's configuration, its people and its audit for admins, the call
// flow's check and trace, and each user's own settings (design D3).
//
//	pbx-tui                                            pbxd on this machine, as its administrator
//	pbx-tui --daemon wss://pbx.example.com:7444/clients  signs in, the token kept for next time
//
// Every action is a button where the thing is, as the window's are: no
// keys of the terminal's own (the owner, 2026-11-20: the GUI has none);
// Tab and Enter or Space reach them, and the mouse. Ctrl+Q and Alt+X, every
// suite TUI's quit, quit (the owner, 2026-11-18).
package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"slices"
	"sync/atomic"

	"github.com/codemodify/comms-pbx/internal/link"
	"github.com/codemodify/comms-pbx/pbxapi"
	"goframework.io/cliflags"
	"goframework.io/terminal"
	ui "goframework.io/terminal-ui"
	widgets "goframework.io/terminal-ui-widgets"
	"goframework.io/terminal-ui-widgets/owntheme"
)

// Version is pbx-tui's.
const Version = "0.1.0"

type flags struct {
	Daemon string `flagName:"daemon" flagDescription:"pbxd's address: its Unix socket on this machine by default, or wss://host:7444/clients"`
	SignIn bool   `flagName:"signin" flagDescription:"sign in again, forgetting the token kept for the address"`
}

func main() {
	width := 0
	if size, err := terminal.SizeOf(os.Stdout); err == nil {
		width = size.Columns
	}
	if err := cliflags.Execute(command, cliflags.HelpWidth(width)); err != nil {
		fmt.Fprintln(os.Stderr, "pbx-tui:", err)
		os.Exit(1)
	}
}

func command() (*cliflags.Command, error) {
	return &cliflags.Command{
		Name:        "pbx-tui",
		Description: "comms-pbx in a terminal",
		Flags:       &flags{},
		Examples:    []string{"pbx-tui", "pbx-tui --daemon wss://pbx.example.com:7444/clients"},
		Handler:     func(invocation *cliflags.Invocation) error { return run(invocation.Flags.(*flags)) },
	}, nil
}

func run(given *flags) error {
	address := given.Daemon
	if address == "" {
		var err error
		if address, err = link.DefaultAddress(); err != nil {
			return err
		}
	}
	if given.SignIn {
		link.SaveToken(address, "")
	}
	ctx, quit := context.WithCancel(context.Background())
	defer quit()

	themePath := themeFile()
	// Light until Dark is picked in Settings (the owner, 2026-11-18)
	app := ui.New(ui.Options{Mouse: ui.MouseClicks, Title: "comms-pbx", Theme: owntheme.Theme(owntheme.Read(themePath))})
	terminalKeys(app)
	t := &tui{app: app, ctx: ctx, address: address, status: widgets.NewStatusBar(), body: ui.Column(), themePath: themePath}
	t.body.SetHeight(ui.Fill(1))
	t.status.SetLeft("connecting to " + address)
	t.body.Add(widgets.NewLabel("Connecting…"))
	go t.connect(link.Token(address))
	// the top line, as the window's title bar: Tenant (providers) and Sign
	// out (signed in) once connected, Settings at its end
	t.settings = widgets.NewButton("Settings", t.openSettings)
	t.top = ui.Row(ui.NewSpacer(), t.settings)
	t.top.SetGap(1)
	err := app.Run(ui.Column(t.top, t.body, t.status))
	if t.pbx != nil {
		t.pbx.Close()
	}
	return err
}

// terminalKeys leaves the terminal only the window's keys (the owner,
// 2026-11-18): Ctrl+Q quits, as the header says, and Alt+X, every suite
// TUI's quit; terminal-ui's Ctrl+C quit, Ctrl+L redraw and Ctrl+Z suspend
// have no meaning in the window, so they go.
func terminalKeys(app *ui.App) {
	app.Bind("app.quit", "ctrl+q", "alt+x")
	app.Bind("app.suspend")
	app.Bind("app.redraw")
}

// tui is the app and what it shows.
type tui struct {
	app     *ui.App
	ctx     context.Context
	address string
	pbx     *link.PBX
	me      pbxapi.Me
	status  *widgets.StatusBar
	body    *ui.Flex

	generation atomic.Int64 // of the connection being made or kept
	refreshing bool         // a refresh for states that moved is on its way

	themePath string // where the theme picked is kept (themeFile)
	top       *ui.Flex       // the top line
	settings  *widgets.Button // Settings, at the top line's end

	tenant   pbxapi.Tenant // the tenant shown
	tabs     *widgets.Tabs
	pages    []page
	tenantID string
}

// page is a tab's: refreshed when shown, when pbxd says something changed,
// and when the tenant shown changes.
type page struct {
	title   string
	widget  ui.Widget
	refresh func()
	focus   interface{ Focus() } // what has the focus when the page shows; nil for the page's first
}

// call runs work off the UI goroutine; its error shows as a toast.
func (thisRef *tui) call(work func(ctx context.Context) error) {
	go func() {
		if err := work(thisRef.ctx); err != nil {
			thisRef.app.Do(func() { widgets.Notify(thisRef.app, link.Message(err), widgets.Failure) })
		}
	}()
}

// connect connects with token ("" for none), then shows the PBX, or the
// sign-in form when pbxd wants one.
func (thisRef *tui) connect(token string) {
	generation := thisRef.generation.Add(1) // a connection given up on says nothing more
	pbx, err := link.Connect(thisRef.ctx, link.Options{
		Address: thisRef.address, Name: "pbx-tui", Version: Version, Token: token,
		Changed: func(state string, tenants []string) { thisRef.app.Do(func() { thisRef.changed(state, tenants) }) },
		Connected: func(connected bool) {
			thisRef.app.Do(func() {
				if thisRef.generation.Load() != generation {
					return
				}
				if connected {
					thisRef.status.SetRight("connected")
				} else {
					thisRef.status.SetRight("connection lost, connecting again…")
				}
			})
		},
	})
	if err != nil && token != "" {
		// the token is no longer good: sign in again
		link.SaveToken(thisRef.address, "")
		thisRef.connect("")
		return
	}
	if err != nil {
		thisRef.app.Do(func() {
			thisRef.show(widgets.NewLabel("pbxd is not reachable at " + thisRef.address + ": " + err.Error()))
		})
		return
	}
	me, err := pbx.Auth.Me(thisRef.ctx)
	if errors.Is(err, pbxapi.ErrNotSignedIn) {
		thisRef.generation.Add(1)
		pbx.Close()
		thisRef.app.Do(thisRef.signIn)
		return
	}
	if err != nil {
		pbx.Close()
		thisRef.app.Do(func() { thisRef.show(widgets.NewLabel("pbxd: " + link.Message(err))) })
		return
	}
	var tenants []pbxapi.Tenant
	if me.Role == pbxapi.RoleProvider {
		tenants, _ = pbx.Tenants.List(thisRef.ctx)
	}
	thisRef.app.Do(func() {
		thisRef.pbx, thisRef.me = pbx, me
		switch {
		case me.Tenant != nil:
			thisRef.tenant = *me.Tenant
		case len(tenants) > 0:
			thisRef.tenant = tenants[0]
		}
		thisRef.main()
	})
}

func (thisRef *tui) show(widget ui.Widget) {
	thisRef.body.Clear()
	if node, ok := widget.(interface{ SetHeight(ui.Dimension) }); ok {
		node.SetHeight(ui.Fill(1))
	}
	thisRef.body.Add(widget)
}

// signIn asks for a login and a password.
func (thisRef *tui) signIn() {
	thisRef.status.SetLeft("sign in to " + thisRef.address)
	form := widgets.NewForm()
	form.SetLabelWidth(10)
	login := widgets.NewTextField("alice@acme, or admin")
	form.AddField("login", "Login", login).Required()
	form.AddField("password", "Password", widgets.NewPasswordField("")).Required()
	form.SetButtons("Sign in", "Quit")
	form.OnCancel(thisRef.app.Quit)
	form.OnSubmit(func(values map[string]any) {
		login, password := values["login"].(string), values["password"].(string)
		thisRef.call(func(ctx context.Context) error {
			token, err := link.SignIn(ctx, thisRef.address, "pbx-tui", Version, login, password)
			if err != nil && token == "" {
				return err
			}
			thisRef.connect(token)
			return nil
		})
	})
	box := ui.Column(widgets.NewLabel("comms-pbx at "+thisRef.address), form)
	box.SetBorder(true, "Sign in")
	box.SetPadding(ui.Symmetric(1, 2))
	thisRef.show(ui.Column(box))
	login.Focus()
}

// main shows the PBX: the tabs the caller's role has.
func (thisRef *tui) main() {
	role := thisRef.me.Role
	staff := role == pbxapi.RoleProvider || role == pbxapi.RoleAdmin || role == pbxapi.RoleOperator
	thisRef.pages = nil
	if staff {
		thisRef.pages = append(thisRef.pages, newObjects(thisRef), newCheck(thisRef), newTrace(thisRef), newUsers(thisRef))
	}
	if thisRef.tenant.ID != "" || staff {
		thisRef.pages = append(thisRef.pages, newCalls(thisRef), newVoicemail(thisRef), newPhones(thisRef))
	}
	if staff {
		thisRef.pages = append(thisRef.pages, newTrunks(thisRef))
	}
	if role == pbxapi.RoleProvider || role == pbxapi.RoleAdmin {
		thisRef.pages = append(thisRef.pages, newAudit(thisRef))
	}
	if role == pbxapi.RoleProvider {
		thisRef.pages = append(thisRef.pages, newTenants(thisRef))
	}
	if !thisRef.me.Local {
		thisRef.pages = append(thisRef.pages, newMe(thisRef))
	}
	thisRef.tabs = widgets.NewTabs()
	for _, p := range thisRef.pages {
		thisRef.tabs.AddTab(p.title, p.widget)
	}
	thisRef.tabs.SetHeight(ui.Fill(1))
	thisRef.tabs.OnChange(func(index int) {
		thisRef.pages[index].refresh()
		thisRef.focusPage(index)
	})

	thisRef.top.Clear()
	thisRef.top.Add(ui.NewSpacer())
	if role == pbxapi.RoleProvider {
		thisRef.top.Add(widgets.NewButton("Tenant", thisRef.chooseTenant))
	}
	if !thisRef.me.Local {
		thisRef.top.Add(widgets.NewButton("Sign out", thisRef.signOut))
	}
	thisRef.top.Add(thisRef.settings)
	thisRef.show(thisRef.tabs)
	thisRef.showWho()
	thisRef.refresh()
	thisRef.focusPage(0)
}

// focusPage gives the focus to page index's widget for it.
func (thisRef *tui) focusPage(index int) {
	if focus := thisRef.pages[index].focus; focus != nil {
		focus.Focus()
	} else if node, ok := thisRef.pages[index].widget.(interface{ Focus() }); ok {
		node.Focus()
	}
}

func (thisRef *tui) showWho() {
	text := link.Who(thisRef.me)
	if thisRef.tenant.ID != "" {
		text += " · tenant " + thisRef.tenant.Slug + " (" + thisRef.tenant.Name + ")"
	} else if thisRef.me.Role == pbxapi.RoleProvider {
		text += " · no tenant yet: add one in Tenants"
	}
	thisRef.status.SetLeft(text)
}

func (thisRef *tui) refresh() {
	if thisRef.tabs != nil && len(thisRef.pages) > 0 {
		thisRef.pages[thisRef.tabs.Selected()].refresh()
	}
}

// changed refreshes the page shown when one of pbxd's states moved (R13),
// once for the states that moved together; a provider shown no tenant is
// shown the first that comes.
func (thisRef *tui) changed(state string, tenants []string) {
	if state == pbxapi.TenantsState && thisRef.me.Role == pbxapi.RoleProvider && thisRef.tenant.ID == "" {
		if i := slices.IndexFunc(tenants, func(id string) bool { return id != "" }); i >= 0 {
			id := tenants[i]
			thisRef.tenant.ID = id
			thisRef.call(func(ctx context.Context) error {
				all, err := thisRef.pbx.Tenants.List(ctx)
				thisRef.app.Do(func() {
					for _, tenant := range all {
						if tenant.ID == id {
							thisRef.tenant = tenant
						}
					}
					thisRef.showWho()
				})
				return err
			})
		}
	}
	if thisRef.refreshing {
		return
	}
	thisRef.refreshing = true
	go thisRef.app.Do(func() {
		thisRef.refreshing = false
		thisRef.refresh()
	})
}

func (thisRef *tui) chooseTenant() {
	thisRef.call(func(ctx context.Context) error {
		tenants, err := thisRef.pbx.Tenants.List(ctx)
		if err != nil {
			return err
		}
		thisRef.app.Do(func() {
			if len(tenants) == 0 {
				widgets.Notify(thisRef.app, "No tenants yet: add one in Tenants", widgets.Info)
				return
			}
			items := make([]widgets.MenuItem, len(tenants))
			for i, tenant := range tenants {
				items[i] = widgets.MenuItem{Title: widgets.EscapeMnemonic(tenant.Slug + "  " + tenant.Name), Run: func() {
					thisRef.tenant = tenant
					thisRef.showWho()
					thisRef.refresh()
				}}
			}
			widgets.ShowMenu(thisRef.app, items, ui.Centered())
		})
		return nil
	})
}

func (thisRef *tui) signOut() {
	thisRef.call(func(ctx context.Context) error {
		err := thisRef.pbx.Auth.SignOut(ctx)
		link.SaveToken(thisRef.address, "")
		thisRef.app.Do(thisRef.app.Quit)
		return err
	})
}

// withButtons is a table under a line of buttons at its end, as the
// window's toolbars over its tables: what the table's selection is acted
// on with (the owner, 2026-11-20: every action a visible control).
func withButtons(table ui.Widget, buttons ...*widgets.Button) ui.Widget {
	line := ui.Row(ui.NewSpacer())
	line.SetGap(1)
	for _, button := range buttons {
		line.Add(button)
	}
	column := ui.Column(line, table)
	column.SetWidth(ui.Fill(1))
	column.SetHeight(ui.Fill(1))
	return column
}
