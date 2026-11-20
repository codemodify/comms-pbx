package main

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/codemodify/comms-pbx/internal/link"
	"github.com/codemodify/comms-pbx/pbxapi"
	widgets "goframework.io/desktop-ui-widgets"
	"goframework.io/desktop-ui/widget"
)

// dialog shows body in a modal card titled title, with buttons; a button's
// run (nil: just close) reports whether the dialog closes, an error shown
// in the card instead.
type action struct {
	title string
	role  widgets.ButtonRole
	run   func(done func(error)) // calls done(nil) to close, done(err) to show err
}

func (thisRef *gui) dialog(title string, body widget.Component, actions ...action) {
	message := widgets.NewLabel("")
	var overlay *widgets.Overlay
	closeIt := func() { widget.DismissOverlay(overlay) }
	box := widgets.NewButtonBox()
	for _, a := range actions {
		a := a
		button := widgets.NewButton(a.title, func() {
			if a.run == nil {
				closeIt()
				return
			}
			message.SetText("")
			a.run(func(err error) {
				thisRef.post(func() {
					if err != nil {
						message.SetText(link.Message(err))
						return
					}
					closeIt()
				})
			})
		})
		if a.role == widgets.RoleAccept {
			button.Primary = true
		}
		box.AddButton(button, a.role)
	}
	card := widgets.NewPanel(title, widgets.NewColumn(body, message, box).WithGap(8).WithPad(8))
	card.Window, card.Raised = true, true
	card.OnClose = closeIt
	overlay = widgets.NewOverlay(card)
	overlay.Modal = true
	overlay.MinCardW = 520
	widget.ShowOverlay(thisRef.window.Content(), overlay)
}

// later runs work off the UI goroutine and hands its error to done.
func (thisRef *gui) later(work func(ctx context.Context) error) func(done func(error)) {
	return func(done func(error)) {
		go func() { done(work(thisRef.ctx)) }()
	}
}

func toolbar(title string, buttons ...widget.Component) widget.Component {
	row := widgets.NewRow(widgets.NewLabel(title), widgets.NewSpacer()).WithGap(6)
	for _, button := range buttons {
		row.Add(button)
	}
	return row
}

func column(header widget.Component, body widget.Component) widget.Component {
	c := widgets.NewColumn(header).WithGap(6)
	c.AddFlex(body, 1)
	return c
}

func columns(titles ...string) []widgets.TableColumn {
	out := make([]widgets.TableColumn, len(titles))
	for i, title := range titles {
		out[i] = widgets.TableColumn{Title: title}
	}
	return out
}

// --- the PBX's objects ----------------------------------------------------------------

var kindTitles = map[string]string{
	pbxapi.KindExtension: "Extensions", pbxapi.KindDevice: "Devices", pbxapi.KindRingGroup: "Ring groups", pbxapi.KindIVR: "IVRs",
	pbxapi.KindTimeCondition: "Time conditions", pbxapi.KindSchedule: "Schedules", pbxapi.KindAnnouncement: "Announcements",
	pbxapi.KindVoicemail: "Voicemail", pbxapi.KindPrompt: "Prompts", pbxapi.KindHTTPLookup: "HTTP lookups", pbxapi.KindProgram: "Programs",
	pbxapi.KindTrunk: "Trunks", pbxapi.KindDID: "DIDs", pbxapi.KindInbound: "Inbound routes", pbxapi.KindOutbound: "Outbound routes",
	pbxapi.KindClassOfServ: "Classes of service",
}

// templates are a new object of each kind, to fill in.
var templates = map[string]pbxapi.Object{
	pbxapi.KindExtension: {Kind: pbxapi.KindExtension, Extension: &pbxapi.Extension{}},
	pbxapi.KindDevice:    {Kind: pbxapi.KindDevice, Device: &pbxapi.Device{Type: pbxapi.DevicePhone}},
	pbxapi.KindRingGroup: {Kind: pbxapi.KindRingGroup, RingGroup: &pbxapi.RingGroup{Strategy: pbxapi.RingAll, Members: []pbxapi.RingMember{{}},
		OnNoAnswer: pbxapi.Destination{Kind: pbxapi.KindVoicemail}}},
	pbxapi.KindIVR: {Kind: pbxapi.KindIVR, IVR: &pbxapi.IVR{DirectDial: true, Options: []pbxapi.IVROption{{Digits: "1", Destination: pbxapi.Destination{Kind: pbxapi.KindExtension}}},
		OnTimeout: pbxapi.Destination{Kind: pbxapi.DestHangup}, OnInvalid: pbxapi.Destination{Kind: pbxapi.DestHangup}}},
	pbxapi.KindTimeCondition: {Kind: pbxapi.KindTimeCondition, TimeCondition: &pbxapi.TimeCondition{Open: pbxapi.Destination{Kind: pbxapi.KindIVR}, Closed: pbxapi.Destination{Kind: pbxapi.KindVoicemail}}},
	pbxapi.KindSchedule: {Kind: pbxapi.KindSchedule, Schedule: &pbxapi.Schedule{TimeZone: time.Local.String(),
		Weekly: []pbxapi.WeeklyHours{{Days: []string{"mon", "tue", "wed", "thu", "fri"}, From: "09:00", To: "17:00"}}}},
	pbxapi.KindAnnouncement: {Kind: pbxapi.KindAnnouncement, Announcement: &pbxapi.Announcement{Then: pbxapi.Destination{Kind: pbxapi.DestHangup}}},
	pbxapi.KindVoicemail:    {Kind: pbxapi.KindVoicemail, Voicemail: &pbxapi.Voicemail{Attach: true}},
	pbxapi.KindPrompt:       {Kind: pbxapi.KindPrompt, Prompt: &pbxapi.Prompt{Language: "en"}},
	pbxapi.KindHTTPLookup: {Kind: pbxapi.KindHTTPLookup, HTTPLookup: &pbxapi.HTTPLookup{URL: "https://", Default: pbxapi.Destination{Kind: pbxapi.DestHangup},
		OnError: pbxapi.Destination{Kind: pbxapi.DestHangup}}},
	pbxapi.KindProgram: {Kind: pbxapi.KindProgram, Program: &pbxapi.Program{OnReturn: pbxapi.Destination{Kind: pbxapi.DestHangup}, OnError: pbxapi.Destination{Kind: pbxapi.DestHangup}}},
	pbxapi.KindTrunk:   {Kind: pbxapi.KindTrunk, Trunk: &pbxapi.Trunk{Mode: pbxapi.TrunkRegister, Transport: "udp", NumberFormat: pbxapi.NumberE164}},
	pbxapi.KindDID:     {Kind: pbxapi.KindDID, Number: "+1", DID: &pbxapi.DID{}},
	pbxapi.KindInbound: {Kind: pbxapi.KindInbound, Inbound: &pbxapi.InboundRoute{Destination: pbxapi.Destination{Kind: pbxapi.KindTimeCondition}}},
	pbxapi.KindOutbound: {Kind: pbxapi.KindOutbound, Outbound: &pbxapi.OutboundRoute{Order: 1, Category: pbxapi.CategoryNational, TrunkIDs: []string{""},
		Patterns: []pbxapi.DialPattern{{Prefix: "9", Match: "NXXNXXXXXX", Prepend: "+1"}}}},
	pbxapi.KindClassOfServ: {Kind: pbxapi.KindClassOfServ, ClassOfServ: &pbxapi.ClassOfServ{Allowed: []string{pbxapi.CategoryLocal, pbxapi.CategoryNational, pbxapi.CategoryMobile}}},
}

type objectsPage struct {
	g       *gui
	kinds   *widgets.ListView
	table   *widgets.TableView
	title   *widgets.Label
	all     []pbxapi.Object
	shown   []pbxapi.Object
	counts  map[string]int
	editing bool
}

func newObjects(g *gui) page {
	p := &objectsPage{g: g, counts: map[string]int{}, editing: g.me.Role == pbxapi.RoleProvider || g.me.Role == pbxapi.RoleAdmin}
	p.kinds = widgets.NewListView(len(pbxapi.Kinds), func(i int) string {
		return fmt.Sprintf("%s (%d)", kindTitles[pbxapi.Kinds[i]], p.counts[pbxapi.Kinds[i]])
	}, func(int) { p.show() })
	p.kinds.Selected = 0
	p.table = widgets.NewTableView(columns("Number", "Name", "ID"), 0, func(row, col int) string {
		if row >= len(p.shown) {
			return ""
		}
		o := p.shown[row]
		switch col {
		case 0:
			return o.Number
		case 1:
			if o.Disabled {
				return o.Name + " (disabled)"
			}
			return o.Name
		}
		return o.ID
	}, nil)
	p.table.OnActivate = func(row int) {
		if row >= 0 && row < len(p.shown) {
			p.edit(p.shown[row])
		}
	}
	p.title = widgets.NewLabel("Extensions")
	buttons := []widget.Component{widgets.NewButton("Used by", p.usedBy)}
	if p.editing {
		buttons = append(buttons, widgets.NewButton("Delete", p.remove), widgets.NewButton("New", p.create))
	}
	header := widgets.NewRow(p.title, widgets.NewSpacer()).WithGap(6)
	for _, b := range buttons {
		header.Add(b)
	}
	split := widgets.NewSplitter(widgets.SplitColumns, p.kinds, column(header, p.table))
	split.Ratio, split.MinA = 0.2, 180
	return page{title: "PBX", content: split, refresh: p.refresh, impl: p}
}

func (thisRef *objectsPage) kind() string { return pbxapi.Kinds[max(thisRef.kinds.Selected, 0)] }

func (thisRef *objectsPage) refresh() {
	tenantID := thisRef.g.tenant.ID
	if tenantID == "" {
		return
	}
	thisRef.g.call(func(ctx context.Context) error {
		objects, err := thisRef.g.pbx.Config.List(ctx, pbxapi.ObjectQuery{TenantID: tenantID})
		if err != nil {
			return err
		}
		thisRef.g.post(func() {
			thisRef.all = objects
			thisRef.counts = map[string]int{}
			for _, o := range objects {
				thisRef.counts[o.Kind]++
			}
			thisRef.kinds.Invalidate()
			thisRef.show()
		})
		return nil
	})
}

func (thisRef *objectsPage) show() {
	kind := thisRef.kind()
	thisRef.shown = thisRef.shown[:0]
	for _, o := range thisRef.all {
		if o.Kind == kind {
			thisRef.shown = append(thisRef.shown, o)
		}
	}
	slices.SortStableFunc(thisRef.shown, func(a, b pbxapi.Object) int {
		return cmp.Or(cmp.Compare(len(a.Number), len(b.Number)), cmp.Compare(a.Number, b.Number))
	})
	thisRef.table.RowCount = len(thisRef.shown)
	thisRef.table.Selected = min(thisRef.table.Selected, len(thisRef.shown)-1)
	thisRef.table.Invalidate()
	thisRef.title.SetText(kindTitles[kind])
}

func (thisRef *objectsPage) selected() (pbxapi.Object, bool) {
	row := thisRef.table.Selected
	if row < 0 || row >= len(thisRef.shown) {
		return pbxapi.Object{}, false
	}
	return thisRef.shown[row], true
}

func (thisRef *objectsPage) create() {
	if thisRef.g.tenant.ID == "" {
		thisRef.g.toast("Add a tenant first", widgets.ToastWarning)
		return
	}
	thisRef.editor("New "+strings.TrimSuffix(kindTitles[thisRef.kind()], "s"), templates[thisRef.kind()])
}

func (thisRef *objectsPage) edit(o pbxapi.Object) { thisRef.editor(o.Kind+" "+o.Name, o) }

func (thisRef *objectsPage) editor(title string, o pbxapi.Object) {
	data, _ := json.MarshalIndent(o, "", "  ")
	area := widgets.NewTextArea(string(data), "", nil)
	body := widgets.NewHeightBox(420, area)
	actions := []action{{title: "Close", role: widgets.RoleReject}}
	if thisRef.editing {
		actions = []action{{title: "Cancel", role: widgets.RoleReject}, {title: "Save", role: widgets.RoleAccept, run: thisRef.g.later(func(ctx context.Context) error {
			var edited pbxapi.Object
			decoder := json.NewDecoder(strings.NewReader(area.Text))
			decoder.DisallowUnknownFields()
			if err := decoder.Decode(&edited); err != nil {
				return fmt.Errorf("JSON: %w", err)
			}
			if edited.TenantID == "" {
				edited.TenantID = thisRef.g.tenant.ID
			}
			kept, err := thisRef.g.pbx.Config.Put(ctx, edited)
			if err == nil {
				thisRef.g.post(func() { thisRef.g.toast("Saved "+kept.Kind+" "+kept.Name, widgets.ToastSuccess) })
			}
			return err
		})}}
	}
	thisRef.g.dialog(title, body, actions...)
}

func (thisRef *objectsPage) remove() {
	o, ok := thisRef.selected()
	if !ok {
		return
	}
	widgets.Confirm(thisRef.g.window.Content(), "Delete", fmt.Sprintf("Delete %s %q?", o.Kind, o.Name), func(yes bool) {
		if !yes {
			return
		}
		thisRef.g.call(func(ctx context.Context) error {
			err := thisRef.g.pbx.Config.Delete(ctx, o.ID)
			if errors.Is(err, pbxapi.ErrInUse) {
				thisRef.g.post(thisRef.usedBy)
				return fmt.Errorf("%s %q is in use", o.Kind, o.Name)
			}
			return err
		})
	}, widgets.DefaultButton(widgets.ResultNo))
}

func (thisRef *objectsPage) usedBy() {
	o, ok := thisRef.selected()
	if !ok {
		return
	}
	thisRef.g.call(func(ctx context.Context) error {
		users, err := thisRef.g.pbx.Config.UsedBy(ctx, o.ID)
		if err != nil {
			return err
		}
		lines := []string{}
		for _, user := range users {
			lines = append(lines, "• "+user.Kind+" "+user.Name)
		}
		if len(lines) == 0 {
			lines = append(lines, "Nothing points at it.")
		}
		thisRef.g.post(func() { widgets.Info(thisRef.g.window.Content(), "Used by: "+o.Name, strings.Join(lines, "\n"), nil) })
		return nil
	})
}

// --- Check and Trace ------------------------------------------------------------------

func newCheck(g *gui) page {
	var problems []pbxapi.Problem
	title := widgets.NewLabel("Check")
	table := widgets.NewTableView([]widgets.TableColumn{{Title: "", Width: 80}, {Title: "Problem"}}, 0, func(row, col int) string {
		if row >= len(problems) {
			return ""
		}
		if col == 0 {
			return problems[row].Severity
		}
		return problems[row].Message
	}, nil)
	refresh := func() {
		tenantID := g.tenant.ID
		if tenantID == "" {
			return
		}
		g.call(func(ctx context.Context) error {
			found, err := g.pbx.Config.Check(ctx, tenantID)
			if err != nil {
				return err
			}
			g.post(func() {
				problems = found
				table.RowCount = len(found)
				table.Invalidate()
				if len(found) == 0 {
					title.SetText("No problems: every call has somewhere to go")
				} else {
					title.SetText(fmt.Sprintf("%d problem(s)", len(found)))
				}
			})
			return nil
		})
	}
	return page{title: "Check", content: column(title, table), refresh: refresh}
}

// tracePage asks what a call would do.
type tracePage struct {
	g                               *gui
	to, from, extension, at, digits *widgets.TextField
	answer                          *widgets.Checkbox
	result                          *widgets.Label
	table                           *widgets.TableView
	trace                           pbxapi.Trace
}

func newTrace(g *gui) page {
	p := &tracePage{g: g,
		to:        widgets.NewTextField("", "+12125550100, or a number an extension dials", nil),
		from:      widgets.NewTextField("", "the caller's number", nil),
		extension: widgets.NewTextField("", "the calling extension's number, for a call from inside", nil),
		at:        widgets.NewTextField("", "2026-12-24 10:00 in your time zone; now when empty", nil),
		digits:    widgets.NewTextField("", "what the caller presses at menus: 1,201", nil),
		answer:    widgets.NewCheckbox("Rung phones answer", false, nil),
		result:    widgets.NewLabel(""),
	}
	p.table = widgets.NewTableView([]widgets.TableColumn{{Title: "", Width: 36}, {Title: "Where", Width: 130}, {Title: "", Width: 180}, {Title: "What happens"}}, 0,
		func(row, col int) string {
			if row >= len(p.trace.Steps) {
				return ""
			}
			step := p.trace.Steps[row]
			return [...]string{fmt.Sprint(row + 1), step.Kind, step.Name, step.Detail}[col]
		}, nil)
	p.to.OnSubmit = func(string) { p.run() }
	form := widgets.NewForm()
	form.AddRow("To", p.to)
	form.AddRow("From", p.from)
	form.AddRow("Extension", p.extension)
	form.AddRow("At", p.at)
	form.AddRow("Presses", p.digits)
	form.AddRow("", p.answer)
	button := widgets.NewButton("Trace", p.run)
	button.Primary = true
	header := widgets.NewColumn(widgets.NewWidthBox(640, form), widgets.NewRow(button, p.result).WithGap(12)).WithGap(8)
	return page{title: "Trace", content: column(header, p.table), refresh: func() {}, impl: p}
}

func (thisRef *tracePage) run() {
	g := thisRef.g
	in := pbxapi.TraceInput{TenantID: g.tenant.ID, To: strings.TrimSpace(thisRef.to.Text), From: strings.TrimSpace(thisRef.from.Text), Answer: thisRef.answer.Checked}
	if text := strings.TrimSpace(thisRef.at.Text); text != "" {
		parsed, err := time.ParseInLocation("2006-01-02 15:04", text, time.Local)
		if err != nil {
			g.toast("At: as 2026-12-24 10:00", widgets.ToastError)
			return
		}
		in.At = parsed
	}
	if text := strings.TrimSpace(thisRef.digits.Text); text != "" {
		for _, d := range strings.Split(text, ",") {
			in.Digits = append(in.Digits, strings.TrimSpace(d))
		}
	}
	number := strings.TrimSpace(thisRef.extension.Text)
	g.call(func(ctx context.Context) error {
		if number != "" {
			extensions, err := g.pbx.Config.List(ctx, pbxapi.ObjectQuery{TenantID: in.TenantID, Kind: pbxapi.KindExtension})
			if err != nil {
				return err
			}
			for _, o := range extensions {
				if o.Number == number {
					in.ExtensionID = o.ID
				}
			}
			if in.ExtensionID == "" {
				return fmt.Errorf("no extension %s", number)
			}
		}
		got, err := g.pbx.Config.Trace(ctx, in)
		if err != nil {
			return err
		}
		g.post(func() {
			thisRef.trace = got
			thisRef.table.RowCount = len(got.Steps)
			thisRef.table.Invalidate()
			thisRef.result.SetText("→ " + got.End)
		})
		return nil
	})
}

// --- Users, Audit, Tenants -----------------------------------------------------------------

func newUsers(g *gui) page {
	var users []pbxapi.User
	managing := g.me.Role == pbxapi.RoleProvider || g.me.Role == pbxapi.RoleAdmin
	title := widgets.NewLabel("Users")
	table := widgets.NewTableView(columns("User", "Role", "Name", "E-mail", ""), 0, func(row, col int) string {
		if row >= len(users) {
			return ""
		}
		u := users[row]
		state := ""
		if u.Disabled {
			state = "disabled"
		}
		return [...]string{u.Username, u.Role, u.DisplayName, u.Email, state}[col]
	}, nil)
	roles := func() []string {
		if g.tenant.ID == "" {
			return []string{pbxapi.RoleProvider}
		}
		return []string{pbxapi.RoleUser, pbxapi.RoleOperator, pbxapi.RoleAdmin}
	}
	refresh := func() {
		tenantID := g.tenant.ID
		g.call(func(ctx context.Context) error {
			list, err := g.pbx.Users.List(ctx, tenantID)
			if err != nil {
				return err
			}
			g.post(func() {
				users = list
				table.RowCount = len(list)
				table.Invalidate()
				if tenantID == "" {
					title.SetText("Providers")
				} else {
					title.SetText("Users of " + g.tenant.Slug)
				}
			})
			return nil
		})
	}
	create := func() {
		username, name, email := widgets.NewTextField("", "alice", nil), widgets.NewTextField("", "", nil), widgets.NewTextField("", "", nil)
		role := widgets.NewComboBox(roles(), 0, nil)
		password := widgets.NewSecretField("10 characters at least")
		form := widgets.NewForm()
		form.AddRow("User name", username)
		form.AddRow("Name", name)
		form.AddRow("E-mail", email)
		form.AddRow("Role", role)
		form.AddRow("Password", password)
		g.dialog("New user", form, action{title: "Cancel", role: widgets.RoleReject}, action{title: "Add", role: widgets.RoleAccept, run: g.later(func(ctx context.Context) error {
			in := pbxapi.UserInput{TenantID: g.tenant.ID, Username: username.Text, DisplayName: name.Text, Email: email.Text,
				Role: roles()[max(role.Selected, 0)], Password: string(password.Bytes())}
			_, err := g.pbx.Users.Create(ctx, in)
			return err
		})})
		username.RequestFocus()
	}
	edit := func(row int) {
		if row < 0 || row >= len(users) {
			return
		}
		user := users[row]
		name, email := widgets.NewTextField(user.DisplayName, "", nil), widgets.NewTextField(user.Email, "", nil)
		role := widgets.NewComboBox(roles(), max(slices.Index(roles(), user.Role), 0), nil)
		disabled := widgets.NewCheckbox("Disabled: cannot sign in", user.Disabled, nil)
		password := widgets.NewSecretField("leave empty to keep it")
		form := widgets.NewForm()
		form.AddRow("Name", name)
		form.AddRow("E-mail", email)
		form.AddRow("Role", role)
		form.AddRow("", disabled)
		form.AddRow("New password", password)
		g.dialog("User "+user.Username, form,
			action{title: "Delete", role: widgets.RoleDestructive, run: g.later(func(ctx context.Context) error { return g.pbx.Users.Delete(ctx, user.ID) })},
			action{title: "Cancel", role: widgets.RoleReject},
			action{title: "Save", role: widgets.RoleAccept, run: g.later(func(ctx context.Context) error {
				user.DisplayName, user.Email, user.Role, user.Disabled = name.Text, email.Text, roles()[max(role.Selected, 0)], disabled.Checked
				if _, err := g.pbx.Users.Update(ctx, user); err != nil {
					return err
				}
				if secret := password.Bytes(); len(secret) > 0 {
					return g.pbx.Users.SetPassword(ctx, pbxapi.PasswordInput{UserID: user.ID, Password: string(secret)})
				}
				return nil
			})})
	}
	var header widget.Component = toolbar("Users")
	if managing {
		table.OnActivate = edit
		header = toolbar("", widgets.NewButton("Edit", func() { edit(table.Selected) }), widgets.NewButton("New", create))
	}
	return page{title: "Users", content: column(widgets.NewColumn(title, header).WithGap(4), table), refresh: refresh}
}

func newAudit(g *gui) page {
	var entries []pbxapi.AuditEntry
	table := widgets.NewTableView([]widgets.TableColumn{{Title: "When", Width: 160}, {Title: "Who", Width: 160}, {Title: "Did", Width: 140}, {Title: "To"}, {Title: ""}}, 0,
		func(row, col int) string {
			if row >= len(entries) {
				return ""
			}
			e := entries[row]
			return [...]string{e.At.Local().Format(time.DateTime), e.Actor, e.Action, e.Object, e.Detail}[col]
		}, nil)
	refresh := func() {
		query := pbxapi.AuditQuery{TenantID: g.tenant.ID, Limit: 500}
		if g.me.Role == pbxapi.RoleProvider {
			query.TenantID = ""
		}
		g.call(func(ctx context.Context) error {
			list, err := g.pbx.Audit.List(ctx, query)
			if err != nil {
				return err
			}
			g.post(func() { entries = list; table.RowCount = len(list); table.Invalidate() })
			return nil
		})
	}
	return page{title: "Audit", content: column(widgets.NewLabel("Audit"), table), refresh: refresh}
}

func newTenants(g *gui) page {
	var tenants []pbxapi.Tenant
	var assignments []pbxapi.Assignment
	table := widgets.NewTableView(columns("Slug", "Name", "Numbers and phones", "Created", ""), 0, func(row, col int) string {
		if row >= len(tenants) {
			return ""
		}
		t := tenants[row]
		state := ""
		if t.Disabled {
			state = "disabled"
		}
		if col == 2 {
			return link.Assigned(assignments, t.ID)
		}
		return [...]string{t.Slug, t.Name, "", t.Created.Local().Format("2006-01-02"), state}[col]
	}, nil)
	refresh := func() {
		g.call(func(ctx context.Context) error {
			list, err := g.pbx.Tenants.List(ctx)
			if err != nil {
				return err
			}
			assigned, err := g.pbx.Tenants.Assignments(ctx, "")
			if err != nil {
				return err
			}
			g.post(func() { tenants, assignments = list, assigned; table.RowCount = len(list); table.Invalidate() })
			return nil
		})
	}
	// assign hands a tenant DIDs and desk phones' MACs, or takes them back:
	// what its admins may route and provision
	assign := func(row int) {
		if row < 0 || row >= len(tenants) {
			return
		}
		t := tenants[row]
		dids, macs := widgets.NewTextField("", "+12125550100..199, +13105550000", nil), widgets.NewTextField("", "the desk phones shipped to it: 0004f2aabbcc", nil)
		undids, unmacs := widgets.NewTextField("", "each let go of first: no DID or phone on it", nil), widgets.NewTextField("", "", nil)
		form := widgets.NewForm()
		form.AddRow("Assigned", widgets.NewLabel(link.Assigned(assignments, t.ID)))
		form.AddRow("Assign DIDs", dids)
		form.AddRow("Assign MACs", macs)
		form.AddRow("Take back DIDs", undids)
		form.AddRow("Take back MACs", unmacs)
		g.dialog("Numbers and phones of "+t.Slug, form, action{title: "Cancel", role: widgets.RoleReject},
			action{title: "Save", role: widgets.RoleAccept, run: g.later(func(ctx context.Context) error {
				return link.Assign(ctx, g.pbx.Tenants, t.ID, dids.Text, macs.Text, undids.Text, unmacs.Text)
			})})
	}
	create := func() {
		slug, name := widgets.NewTextField("", "acme: in logins (alice@acme) and SIP domains", nil), widgets.NewTextField("", "Acme Inc.", nil)
		form := widgets.NewForm()
		form.AddRow("Slug", slug)
		form.AddRow("Name", name)
		g.dialog("New tenant", form, action{title: "Cancel", role: widgets.RoleReject}, action{title: "Add", role: widgets.RoleAccept, run: g.later(func(ctx context.Context) error {
			made, err := g.pbx.Tenants.Create(ctx, pbxapi.TenantInput{Slug: slug.Text, Name: name.Text})
			if err == nil && g.tenant.ID == "" {
				g.post(func() { g.tenant = made; g.showWho() })
			}
			return err
		})})
	}
	edit := func(row int) {
		if row < 0 || row >= len(tenants) {
			return
		}
		t := tenants[row]
		name := widgets.NewTextField(t.Name, "", nil)
		disabled := widgets.NewCheckbox("Disabled: its users cannot sign in", t.Disabled, nil)
		form := widgets.NewForm()
		form.AddRow("Name", name)
		form.AddRow("", disabled)
		g.dialog("Tenant "+t.Slug, form,
			action{title: "Delete", role: widgets.RoleDestructive, run: func(done func(error)) {
				widgets.Confirm(g.window.Content(), "Delete "+t.Slug, "Delete tenant "+t.Slug+" and everything it owns: its users, numbers, extensions, routes?", func(yes bool) {
					if !yes {
						done(errors.New("not deleted"))
						return
					}
					g.later(func(ctx context.Context) error { return g.pbx.Tenants.Delete(ctx, t.ID) })(done)
				}, widgets.DefaultButton(widgets.ResultNo))
			}},
			action{title: "Cancel", role: widgets.RoleReject},
			action{title: "Save", role: widgets.RoleAccept, run: g.later(func(ctx context.Context) error {
				t.Name, t.Disabled = name.Text, disabled.Checked
				_, err := g.pbx.Tenants.Update(ctx, t)
				return err
			})})
	}
	table.OnActivate = edit
	header := toolbar("Tenants", widgets.NewButton("Edit", func() { edit(table.Selected) }),
		widgets.NewButton("Numbers", func() { assign(table.Selected) }), widgets.NewButton("New", create))
	return page{title: "Tenants", content: column(header, table), refresh: refresh, impl: table}
}

// --- Me ------------------------------------------------------------------------------------

func newMe(g *gui) page {
	var extension, voicemail pbxapi.Object
	heading := widgets.NewLabel("")
	dnd := widgets.NewCheckbox("Do not disturb: calls go where a busy line's go", false, nil)
	always := widgets.NewTextField("", "a number; empty for none", nil)
	busy := widgets.NewTextField("", "", nil)
	noAnswer := widgets.NewTextField("", "", nil)
	pin := widgets.NewTextField("", "4 to 10 digits", nil)
	form := widgets.NewForm()
	form.AddRow("", dnd)
	form.AddRow("Forward all calls to", always)
	form.AddRow("Forward when busy", busy)
	form.AddRow("Forward unanswered", noAnswer)
	form.AddRow("Voicemail PIN", pin)
	save := widgets.NewButton("Save", func() {
		if extension.ID == "" {
			return
		}
		ext, vm := extension, voicemail
		e := *ext.Extension
		e.DND, e.ForwardAlways, e.ForwardBusy, e.ForwardNoAnswer = dnd.Checked, strings.TrimSpace(always.Text), strings.TrimSpace(busy.Text), strings.TrimSpace(noAnswer.Text)
		ext.Extension = &e
		newPIN := pin.Text
		g.call(func(ctx context.Context) error {
			if _, err := g.pbx.Config.Put(ctx, ext); err != nil {
				return err
			}
			if vm.ID != "" && newPIN != vm.Voicemail.PIN {
				v := *vm.Voicemail
				v.PIN = newPIN
				vm.Voicemail = &v
				if _, err := g.pbx.Config.Put(ctx, vm); err != nil {
					return err
				}
			}
			g.post(func() { g.toast("Saved", widgets.ToastSuccess) })
			return nil
		})
	})
	save.Primary = true
	password := widgets.NewButton("Change password…", func() {
		old, fresh := widgets.NewSecretField(""), widgets.NewSecretField("10 characters at least")
		f := widgets.NewForm()
		f.AddRow("Current password", old)
		f.AddRow("New password", fresh)
		g.dialog("Change password", f, action{title: "Cancel", role: widgets.RoleReject}, action{title: "Change", role: widgets.RoleAccept, run: g.later(func(ctx context.Context) error {
			err := g.pbx.Auth.ChangePassword(ctx, pbxapi.ChangePasswordInput{Old: string(old.Bytes()), New: string(fresh.Bytes())})
			if err == nil {
				g.post(func() { g.toast("Password changed; your other sessions ended", widgets.ToastSuccess) })
			}
			return err
		})})
	})
	refresh := func() {
		g.call(func(ctx context.Context) error {
			objects, err := g.pbx.Config.List(ctx, pbxapi.ObjectQuery{TenantID: g.tenant.ID})
			if err != nil {
				return err
			}
			var ext, vm pbxapi.Object
			for _, o := range objects {
				if o.Kind == pbxapi.KindExtension && o.Extension.UserID == g.me.User.ID && ext.ID == "" {
					ext = o
				}
			}
			for _, o := range objects {
				if ext.ID != "" && o.ID == ext.Extension.VoicemailID {
					vm = o
				}
			}
			g.post(func() {
				extension, voicemail = ext, vm
				if ext.ID == "" {
					heading.SetText("You have no extension yet.")
					return
				}
				heading.SetText("Extension " + ext.Number + " · " + ext.Name)
				dnd.SetChecked(ext.Extension.DND)
				always.SetText(ext.Extension.ForwardAlways)
				busy.SetText(ext.Extension.ForwardBusy)
				noAnswer.SetText(ext.Extension.ForwardNoAnswer)
				if vm.ID != "" {
					pin.SetText(vm.Voicemail.PIN)
				}
			})
			return nil
		})
	}
	content := widgets.NewColumn(heading, widgets.NewWidthBox(560, form), widgets.NewRow(save, password).WithGap(8), widgets.NewSpacer()).WithGap(10)
	return page{title: "Me", content: content, refresh: refresh}
}
