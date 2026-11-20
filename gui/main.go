// Command pbx-gui is comms-pbx's desktop UI, on goframework's desktop-ui:
// the pages the terminal and web UIs show, in a window (Linux on Wayland
// and X11, Windows, macOS).
//
//	pbx-gui                                            pbxd on this machine, as its administrator
//	pbx-gui --daemon wss://pbx.example.com:7444/clients  signs in, the token kept for next time
//	pbx-gui --headless                                 paint the window into pbx-gui.png and exit
package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"sync/atomic"
	"time"

	"github.com/codemodify/comms-pbx/internal/link"
	"github.com/codemodify/comms-pbx/pbxapi"
	"goframework.io/cliflags"
	ui "goframework.io/desktop-ui"
	_ "goframework.io/desktop-ui-platform-all"
	_ "goframework.io/desktop-ui-themes-all" // every theme the person may pick (Settings › Appearance)
	widgets "goframework.io/desktop-ui-widgets"
	"goframework.io/desktop-ui/layout"
	"goframework.io/desktop-ui/platform"
	"goframework.io/desktop-ui/style"
	"goframework.io/desktop-ui/widget"
	"goframework.io/terminal"
)

// Version is pbx-gui's.
const Version = "0.1.0"

type flags struct {
	Daemon   string `flagName:"daemon" flagDescription:"pbxd's address: its Unix socket on this machine by default, or wss://host:7444/clients"`
	SignIn   bool   `flagName:"signin" flagDescription:"sign in again, forgetting the token kept for the address"`
	Headless bool   `flagName:"headless" flagDescription:"paint the window offscreen, write pbx-gui.png into the current folder and exit"`
	Page     int    `flagName:"page" flagDescription:"with --headless: the page to show, 0 for the first"`
}

func main() {
	width := 0
	if size, err := terminal.SizeOf(os.Stdout); err == nil {
		width = size.Columns
	}
	if err := cliflags.Execute(command, cliflags.HelpWidth(width)); err != nil {
		fmt.Fprintln(os.Stderr, "pbx-gui:", err)
		os.Exit(1)
	}
}

func command() (*cliflags.Command, error) {
	return &cliflags.Command{
		Name:        "pbx-gui",
		Description: "comms-pbx in a window",
		Flags:       &flags{},
		Examples:    []string{"pbx-gui", "pbx-gui --daemon wss://pbx.example.com:7444/clients", "pbx-gui --headless"},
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
	application := ui.New(ui.Options{Headless: given.Headless, AppID: "net.codemodify.comms-pbx", Theme: startTheme(themePath), WatchLook: true})
	// the first window fits a 1366x768 screen with a border (the owner's
	// rule for every suite app: 1200x700)
	window, err := application.NewWindow(platform.WindowOptions{Title: "comms-pbx", Width: 1200, Height: 700, MinWidth: 720, MinHeight: 480})
	if err != nil {
		return err
	}
	g := newGUI(application, window, ctx, address, themePath)
	g.setBody(nil)
	go g.connect(link.Token(address))

	if given.Headless {
		deadline := time.Now().Add(3 * time.Second)
		for time.Now().Before(deadline) {
			application.PumpOnce()
			time.Sleep(20 * time.Millisecond)
			if g.tabs != nil && given.Page > 0 && g.tabs.Selected() != given.Page {
				g.tabs.Select(given.Page)
			}
		}
		if err := window.WritePNG("pbx-gui.png"); err != nil {
			return err
		}
		fmt.Println("wrote pbx-gui.png")
		return nil
	}
	return application.Run()
}

// gui is the window and what it shows.
type gui struct {
	app        *ui.Application
	window     *ui.Window
	ctx        context.Context
	address    string
	pbx        *link.PBX
	me         pbxapi.Me
	themePath  string // where the window's own theme is kept (themeFile)

	// the title bar (the window's caption: desktop-ui's own, merged):
	// who is signed in at its start; the tenant shown (providers), Sign out
	// (signed in) and Settings at its end, before the caption buttons
	head          *widgets.HeaderBar
	start, end    *widgets.FlexBox
	settings      *widgets.IconButton
	closeSettings func()
	// a problem shows in a strip under the title bar while it lasts (no
	// status bar: the owner's rule for every suite app)
	problemBar  *widgets.Box
	problemText *widgets.Label
	generation atomic.Int64
	refreshing atomic.Bool // a refresh for states that moved is on its way

	tenant pbxapi.Tenant // the tenant shown
	tabs   *widgets.TabView
	pages  []page
}

// page is a tab's: refreshed when shown, when pbxd says something changed,
// and when the tenant shown changes.
type page struct {
	title   string
	content widget.Component
	refresh func()
	impl    any // the page's own value, for tests
}

func (thisRef *gui) post(work func()) { thisRef.app.Post(work) }

// call runs work off the UI goroutine; its error shows as a toast.
func (thisRef *gui) call(work func(ctx context.Context) error) {
	go func() {
		if err := work(thisRef.ctx); err != nil {
			text := link.Message(err)
			thisRef.post(func() { thisRef.toast(text, widgets.ToastError) })
		}
	}()
}

func (thisRef *gui) toast(text string, kind widgets.ToastKind) {
	widgets.ShowToast(thisRef.window.Content(), text, kind, 4*time.Second)
}

// newGUI is the window's chrome (the suite's rules, the owner
// 2026-11-14/15): its title bar in the caption, merged, with no window
// menu button; Settings at its end; the problem strip.
func newGUI(application *ui.Application, window *ui.Window, ctx context.Context, address, themePath string) *gui {
	g := &gui{app: application, window: window, ctx: ctx, address: address, themePath: themePath}
	g.settings = widgets.NewIconButton(style.IconSettings, "Settings", g.openSettings)
	g.settings.Tip = "Settings: the theme"
	g.start = widgets.NewRow().WithGap(8).WithPadding(6, 0, 0, 0).WithAlign(layout.AlignCenter)
	g.end = widgets.NewRow(g.settings).WithGap(4).WithAlign(layout.AlignCenter)
	g.head = widgets.NewHeaderBar([]widget.Component{g.start}, nil, []widget.Component{g.end})
	window.SetTitleBar(g.head)
	window.SetCaptionStyle(style.CaptionMerged)
	application.SetHideWindowMenu(true)
	g.problemText = widgets.NewLabel("")
	g.problemText.Tone = widgets.ToneWarning
	g.problemText.Wrap = true
	g.problemText.SetAccessibleName("Problem")
	g.problemBar = widgets.NewBox(widgets.BackgroundSurfaceAlt, g.problemText).WithPadding(16, 7, 16, 7).WithRules(style.EdgeBottom)
	g.problemBar.SetVisible(false)
	return g
}

// problem shows text in the strip under the title bar, or hides the
// strip for "".
func (thisRef *gui) problem(text string) {
	thisRef.problemText.SetText(text)
	thisRef.problemBar.SetVisible(text != "")
}

// setBody shows body under the problem strip; nil says it is connecting.
func (thisRef *gui) setBody(body widget.Component) {
	if body == nil {
		body = widgets.NewLabel("Connecting…")
	}
	root := widgets.NewColumn(thisRef.problemBar).WithGap(0)
	root.AddFlex(body, 1)
	thisRef.window.SetContent(root)
}

// setHead puts start at the title bar's start and the end's controls
// before Settings.
func (thisRef *gui) setHead(start []widget.Component, end []widget.Component) {
	thisRef.start.ClearChildren()
	for _, c := range start {
		thisRef.start.Add(c)
	}
	thisRef.end.ClearChildren()
	for _, c := range end {
		thisRef.end.Add(c)
	}
	thisRef.end.Add(thisRef.settings)
}

func (thisRef *gui) connect(token string) {
	generation := thisRef.generation.Add(1)
	pbx, err := link.Connect(thisRef.ctx, link.Options{
		Address: thisRef.address, Name: "pbx-gui", Version: Version, Token: token,
		Changed: func(string, []string) {
			// one refresh for the states that moved together (R13)
			if thisRef.refreshing.CompareAndSwap(false, true) {
				thisRef.post(func() {
					thisRef.refreshing.Store(false)
					thisRef.refresh()
				})
			}
		},
		Connected: func(connected bool) {
			thisRef.post(func() {
				if thisRef.generation.Load() != generation {
					return
				}
				if connected {
					thisRef.problem("")
				} else {
					thisRef.problem("connection lost, connecting again…")
				}
			})
		},
	})
	if err != nil && token != "" {
		link.SaveToken(thisRef.address, "")
		thisRef.connect("")
		return
	}
	if err != nil {
		thisRef.post(func() {
			thisRef.setBody(widgets.NewLabel("pbxd is not reachable at " + thisRef.address + ": " + err.Error()))
		})
		return
	}
	me, err := pbx.Auth.Me(thisRef.ctx)
	if errors.Is(err, pbxapi.ErrNotSignedIn) {
		thisRef.generation.Add(1)
		pbx.Close()
		thisRef.post(thisRef.signIn)
		return
	}
	if err != nil {
		pbx.Close()
		thisRef.post(func() { thisRef.setBody(widgets.NewLabel("pbxd: " + link.Message(err))) })
		return
	}
	var tenants []pbxapi.Tenant
	if me.Role == pbxapi.RoleProvider {
		tenants, _ = pbx.Tenants.List(thisRef.ctx)
	}
	thisRef.post(func() {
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

func (thisRef *gui) signIn() {
	login := widgets.NewTextField("", "alice@acme, or admin", nil)
	password := widgets.NewSecretField("")
	message := widgets.NewLabel("")
	submit := func() {
		secret := string(password.Bytes())
		password.Wipe()
		message.SetText("")
		name := login.Text
		thisRef.call(func(ctx context.Context) error {
			token, err := link.SignIn(ctx, thisRef.address, "pbx-gui", Version, name, secret)
			if err != nil && token == "" {
				thisRef.post(func() { message.SetText(link.Message(err)) })
				return nil
			}
			thisRef.connect(token)
			return nil
		})
	}
	login.OnSubmit = func(string) { password.RequestFocus() }
	password.OnSubmit = func(*widgets.SecretField) { submit() }
	button := widgets.NewButton("Sign in", submit)
	button.Primary = true
	form := widgets.NewForm()
	form.AddRow("Login", login)
	form.AddRow("Password", password)
	card := widgets.NewPanel("Sign in to comms-pbx", widgets.NewColumn(widgets.NewLabel(thisRef.address), form, message,
		widgets.NewRow(widgets.NewSpacer(), button)).WithGap(10).WithPad(12))
	thisRef.setBody(widgets.NewColumn(widgets.NewSpacer(), widgets.NewRow(widgets.NewSpacer(), widgets.NewWidthBox(420, card), widgets.NewSpacer()), widgets.NewSpacer()))
	login.RequestFocus()
}

func (thisRef *gui) main() {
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
	tabs := make([]widgets.Tab, len(thisRef.pages))
	for i, p := range thisRef.pages {
		tabs[i] = widgets.Tab{Title: p.title, Content: widgets.NewPad(8, p.content)}
	}
	thisRef.tabs = widgets.NewTabView(tabs...)
	thisRef.tabs.OnChange = func(int) { thisRef.refresh() }

	var end []widget.Component
	if role == pbxapi.RoleProvider {
		end = append(end, thisRef.tenantPicker())
	}
	if !thisRef.me.Local {
		end = append(end, widgets.NewButton("Sign out", thisRef.signOut))
	}
	thisRef.setHead([]widget.Component{widgets.NewLabel(link.Who(thisRef.me))}, end)
	thisRef.setBody(thisRef.tabs)
	thisRef.refresh()
}

// tenantPicker chooses the tenant shown, for providers.
func (thisRef *gui) tenantPicker() widget.Component {
	var tenants []pbxapi.Tenant
	combo := widgets.NewComboBox(nil, -1, func(index int) {
		if index >= 0 && index < len(tenants) {
			thisRef.tenant = tenants[index]
			thisRef.refresh()
		}
	})
	thisRef.call(func(ctx context.Context) error {
		list, err := thisRef.pbx.Tenants.List(ctx)
		if err != nil {
			return err
		}
		thisRef.post(func() {
			tenants = list
			items, selected := make([]string, len(list)), -1
			for i, tenant := range list {
				items[i] = tenant.Slug + " · " + tenant.Name
				if tenant.ID == thisRef.tenant.ID {
					selected = i
				}
			}
			combo.Items = items
			combo.Select(selected)
		})
		return nil
	})
	return widgets.NewWidthBox(260, combo)
}

func (thisRef *gui) refresh() {
	if thisRef.tabs != nil && len(thisRef.pages) > 0 {
		thisRef.pages[thisRef.tabs.Selected()].refresh()
	}
}

func (thisRef *gui) signOut() {
	thisRef.call(func(ctx context.Context) error {
		err := thisRef.pbx.Auth.SignOut(ctx)
		link.SaveToken(thisRef.address, "")
		thisRef.post(func() { thisRef.app.Quit() })
		return err
	})
}
