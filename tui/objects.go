package main

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/codemodify/comms-pbx/internal/link"
	"github.com/codemodify/comms-pbx/pbxapi"
	ui "goframework.io/terminal-ui"
	text "goframework.io/terminal-ui-text"
	widgets "goframework.io/terminal-ui-widgets"
)

// kindTitles name the kinds as the list shows them.
var kindTitles = map[string]string{
	pbxapi.KindExtension: "Extensions", pbxapi.KindDevice: "Devices", pbxapi.KindRingGroup: "Ring groups", pbxapi.KindIVR: "IVRs",
	pbxapi.KindTimeCondition: "Time conditions", pbxapi.KindSchedule: "Schedules", pbxapi.KindAnnouncement: "Announcements",
	pbxapi.KindVoicemail: "Voicemail", pbxapi.KindPrompt: "Prompts", pbxapi.KindHTTPLookup: "HTTP lookups", pbxapi.KindProgram: "Programs",
	pbxapi.KindTrunk: "Trunks", pbxapi.KindDID: "DIDs", pbxapi.KindInbound: "Inbound routes", pbxapi.KindOutbound: "Outbound routes",
	pbxapi.KindClassOfServ: "Classes of service",
}

// templates are new objects' JSON, to fill in.
var templates = map[string]string{
	pbxapi.KindExtension: `{"kind": "extension", "name": "", "number": "",
 "extension": {"voicemailId": "", "outboundCallerId": ""}}`,
	pbxapi.KindDevice: `{"kind": "device", "name": "",
 "device": {"extensionId": "", "type": "phone", "mac": "", "location": ""}}`,
	pbxapi.KindRingGroup: `{"kind": "ringgroup", "name": "", "number": "",
 "ringgroup": {"strategy": "all", "members": [{"extensionId": ""}],
  "onNoAnswer": {"kind": "voicemail", "id": ""}}}`,
	pbxapi.KindIVR: `{"kind": "ivr", "name": "",
 "ivr": {"greetingId": "", "directDial": true,
  "options": [{"digits": "1", "destination": {"kind": "extension", "id": ""}}],
  "onTimeout": {"kind": "hangup"}, "onInvalid": {"kind": "hangup"}}}`,
	pbxapi.KindTimeCondition: `{"kind": "timecondition", "name": "",
 "timecondition": {"scheduleId": "", "open": {"kind": "ivr", "id": ""}, "closed": {"kind": "voicemail", "id": ""}}}`,
	pbxapi.KindSchedule: `{"kind": "schedule", "name": "",
 "schedule": {"timeZone": "America/New_York",
  "weekly": [{"days": ["mon", "tue", "wed", "thu", "fri"], "from": "09:00", "to": "17:00"}],
  "closed": [{"from": "2026-12-25", "name": "Christmas"}]}}`,
	pbxapi.KindAnnouncement: `{"kind": "announcement", "name": "",
 "announcement": {"promptId": "", "then": {"kind": "hangup"}}}`,
	pbxapi.KindVoicemail: `{"kind": "voicemail", "name": "",
 "voicemail": {"pin": "", "email": "", "attach": true}}`,
	pbxapi.KindPrompt: `{"kind": "prompt", "name": "",
 "prompt": {"language": "en", "text": ""}}`,
	pbxapi.KindHTTPLookup: `{"kind": "httplookup", "name": "",
 "httplookup": {"url": "https://", "results": [{"value": "vip", "destination": {"kind": "extension", "id": ""}}],
  "default": {"kind": "hangup"}, "onError": {"kind": "hangup"}}}`,
	pbxapi.KindProgram: `{"kind": "program", "name": "",
 "program": {"program": "", "onReturn": {"kind": "hangup"}, "onError": {"kind": "hangup"}}}`,
	pbxapi.KindTrunk: `{"kind": "trunk", "name": "",
 "trunk": {"mode": "register", "host": "", "transport": "udp", "username": "", "secret": "", "numberFormat": "e164"}}`,
	pbxapi.KindDID: `{"kind": "did", "name": "", "number": "+1",
 "did": {"trunkId": ""}}`,
	pbxapi.KindInbound: `{"kind": "inbound", "name": "",
 "inbound": {"didId": "", "destination": {"kind": "timecondition", "id": ""}}}`,
	pbxapi.KindOutbound: `{"kind": "outbound", "name": "",
 "outbound": {"order": 1, "category": "national", "trunkIds": [""],
  "patterns": [{"prefix": "9", "match": "NXXNXXXXXX", "prepend": "+1"}]}}`,
	pbxapi.KindClassOfServ: `{"kind": "cos", "name": "",
 "cos": {"allowed": ["local", "national", "mobile"]}}`,
}

// objectsPage is a tenant's objects: the kinds, and the objects of the
// kind chosen.
type objectsPage struct {
	t       *tui
	kinds   *widgets.List
	table   *widgets.Table
	all     []pbxapi.Object
	shown   []pbxapi.Object
	counts  map[string]int
	editing bool // admins edit; operators read
}

func newObjects(t *tui) page {
	p := &objectsPage{t: t, counts: map[string]int{}, editing: t.me.Role == pbxapi.RoleProvider || t.me.Role == pbxapi.RoleAdmin}
	p.kinds = widgets.NewList(len(pbxapi.Kinds), func(painter *ui.Painter, index int, style ui.Style) {
		kind := pbxapi.Kinds[index]
		painter.Text(1, 0, fmt.Sprintf("%-20s%3d", kindTitles[kind], p.counts[kind]), style)
	})
	p.kinds.SetWidth(ui.Cells(26))
	p.kinds.SetBorder(true, "Kinds")
	p.kinds.OnSelect(func(int) { p.show() })
	p.kinds.OnActivate(func(int) { p.table.Focus() })

	p.table = widgets.NewTable([]widgets.Column{
		{Title: "Number", Width: ui.Cells(14)}, {Title: "Name", Width: ui.Fill(2)}, {Title: "Details", Width: ui.Fill(3)}, {Title: "ID", Width: ui.Cells(28)},
	}, 0, func(row, column int) string {
		if row >= len(p.shown) {
			return ""
		}
		o := p.shown[row]
		switch column {
		case 0:
			return o.Number
		case 1:
			if o.Disabled {
				return o.Name + " (disabled)"
			}
			return o.Name
		case 2:
			return p.details(o)
		}
		return o.ID
	})
	p.table.SetWidth(ui.Fill(1))
	p.table.SetBorder(true, "Objects")
	p.table.OnActivate(func(row int) { p.edit(p.shown[row]) })
	if p.editing {
		p.table.AddCommand(ui.Command{Name: "object.new", Title: "New", Keys: []string{"n", "insert"}, Run: p.create})
		p.table.AddCommand(ui.Command{Name: "object.delete", Title: "Delete", Keys: []string{"delete"}, Run: p.remove})
		p.kinds.AddCommand(ui.Command{Name: "object.new", Title: "New", Keys: []string{"n", "insert"}, Run: p.create})
	}
	p.table.AddCommand(ui.Command{Name: "object.usedby", Title: "Used by", Keys: []string{"u"}, Run: p.usedBy})
	row := ui.Row(p.kinds, p.table)
	row.SetHeight(ui.Fill(1))
	return page{title: "PBX", widget: row, refresh: p.refresh, focus: p.kinds}
}

func (thisRef *objectsPage) kind() string { return pbxapi.Kinds[max(thisRef.kinds.Selected(), 0)] }

func (thisRef *objectsPage) refresh() {
	tenantID := thisRef.t.tenant.ID
	if tenantID == "" {
		return
	}
	thisRef.t.call(func(ctx context.Context) error {
		objects, err := thisRef.t.pbx.Config.List(ctx, pbxapi.ObjectQuery{TenantID: tenantID})
		if err != nil {
			return err
		}
		thisRef.t.app.Do(func() {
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
	// dialled things by number, the rest by name (as kept)
	slices.SortStableFunc(thisRef.shown, func(a, b pbxapi.Object) int {
		return cmp.Or(cmp.Compare(len(a.Number), len(b.Number)), cmp.Compare(a.Number, b.Number))
	})
	thisRef.table.SetCount(len(thisRef.shown))
	thisRef.table.SetBorder(true, kindTitles[kind])
	thisRef.table.Invalidate()
}

// name is the object id's kind and name, from what the page holds.
func (thisRef *objectsPage) name(id string) string {
	for _, o := range thisRef.all {
		if o.ID == id {
			if o.Number != "" {
				return o.Number + " " + o.Name
			}
			return o.Name
		}
	}
	return id
}

func (thisRef *objectsPage) destination(d pbxapi.Destination) string {
	switch d.Kind {
	case pbxapi.DestHangup:
		return "hang up"
	case pbxapi.DestExternal:
		return "out to " + d.Number
	case "":
		return "-"
	}
	return d.Kind + " " + thisRef.name(d.ID)
}

// details are a line about o, by kind.
func (thisRef *objectsPage) details(o pbxapi.Object) string {
	switch o.Kind {
	case pbxapi.KindExtension:
		e, parts := o.Extension, []string{}
		if e.DND {
			parts = append(parts, "DND")
		}
		if e.ForwardAlways != "" {
			parts = append(parts, "forwarded to "+e.ForwardAlways)
		}
		if e.VoicemailID != "" {
			parts = append(parts, "voicemail "+thisRef.name(e.VoicemailID))
		}
		return strings.Join(parts, ", ")
	case pbxapi.KindDevice:
		return fmt.Sprintf("%s of %s, user %s", o.Device.Type, thisRef.name(o.Device.ExtensionID), o.Device.Username)
	case pbxapi.KindTrunk:
		return fmt.Sprintf("%s %s:%d/%s", o.Trunk.Mode, o.Trunk.Host, o.Trunk.Port, o.Trunk.Transport)
	case pbxapi.KindDID:
		return "through " + thisRef.name(o.DID.TrunkID)
	case pbxapi.KindInbound:
		from := "any DID"
		if o.Inbound.DIDID != "" {
			from = thisRef.name(o.Inbound.DIDID)
		}
		return from + " → " + thisRef.destination(o.Inbound.Destination)
	case pbxapi.KindOutbound:
		patterns := []string{}
		for _, p := range o.Outbound.Patterns {
			patterns = append(patterns, p.Prefix+"|"+p.Match)
		}
		return fmt.Sprintf("%d. %s: %s", o.Outbound.Order, o.Outbound.Category, strings.Join(patterns, " "))
	case pbxapi.KindClassOfServ:
		return strings.Join(o.ClassOfServ.Allowed, ", ")
	case pbxapi.KindRingGroup:
		return fmt.Sprintf("%d members, %s, then %s", len(o.RingGroup.Members), o.RingGroup.Strategy, thisRef.destination(o.RingGroup.OnNoAnswer))
	case pbxapi.KindIVR:
		return fmt.Sprintf("%d options, timeout → %s", len(o.IVR.Options), thisRef.destination(o.IVR.OnTimeout))
	case pbxapi.KindSchedule:
		return fmt.Sprintf("%s, %d hours, %d closed", o.Schedule.TimeZone, len(o.Schedule.Weekly), len(o.Schedule.Closed))
	case pbxapi.KindTimeCondition:
		return "open → " + thisRef.destination(o.TimeCondition.Open) + ", closed → " + thisRef.destination(o.TimeCondition.Closed)
	case pbxapi.KindAnnouncement:
		return thisRef.name(o.Announcement.PromptID) + " → " + thisRef.destination(o.Announcement.Then)
	case pbxapi.KindVoicemail:
		return o.Voicemail.Email
	case pbxapi.KindPrompt:
		return o.Prompt.Text
	case pbxapi.KindHTTPLookup:
		return o.HTTPLookup.URL
	case pbxapi.KindProgram:
		return o.Program.Program
	}
	return ""
}

func (thisRef *objectsPage) create() {
	if thisRef.t.tenant.ID == "" {
		widgets.Notify(thisRef.t.app, "Add a tenant first", widgets.Warning)
		return
	}
	thisRef.editor("New "+strings.TrimSuffix(kindTitles[thisRef.kind()], "s"), templates[thisRef.kind()], "")
}

func (thisRef *objectsPage) edit(o pbxapi.Object) {
	data, _ := json.MarshalIndent(o, "", " ")
	title := o.Kind + " " + o.Name
	if !thisRef.editing && thisRef.t.me.Role != pbxapi.RoleUser {
		title += " (read only)"
	}
	thisRef.editor(title, string(data), o.ID)
}

// editor shows an object's JSON; Save puts it.
func (thisRef *objectsPage) editor(title, data, id string) {
	area := text.NewTextArea("")
	area.SetText(data)
	area.SetRows(12, max(thisRef.t.app.Size().Height-12, 12))
	message := widgets.NewLabel("")
	message.SetTone(widgets.ToneDanger)
	content := ui.Column(area, message)
	content.SetWidth(ui.Cells(min(max(thisRef.t.app.Size().Width-10, 40), 110)))
	var dialog *widgets.Dialog
	save := widgets.NewButton("Save", func() {
		var o pbxapi.Object
		decoder := json.NewDecoder(strings.NewReader(area.Text()))
		decoder.DisallowUnknownFields()
		if err := decoder.Decode(&o); err != nil {
			message.SetText("JSON: " + err.Error())
			return
		}
		if o.TenantID == "" {
			o.TenantID = thisRef.t.tenant.ID
		}
		thisRef.t.call(func(ctx context.Context) error {
			kept, err := thisRef.t.pbx.Config.Put(ctx, o)
			thisRef.t.app.Do(func() {
				if err != nil {
					message.SetText(link.Message(err))
					return
				}
				dialog.Close()
				widgets.Notify(thisRef.t.app, "Saved "+kept.Kind+" "+kept.Name, widgets.Success)
				thisRef.refresh()
			})
			return nil
		})
	})
	save.SetPrimary(true)
	buttons := []*widgets.Button{widgets.NewButton("Cancel", func() { dialog.Close() })}
	if thisRef.editing {
		buttons = append(buttons, save)
	}
	dialog = widgets.ShowDialog(thisRef.t.app, title, content, buttons...)
	_ = id
	area.Focus()
}

func (thisRef *objectsPage) selected() (pbxapi.Object, bool) {
	row := thisRef.table.Selected()
	if row < 0 || row >= len(thisRef.shown) {
		return pbxapi.Object{}, false
	}
	return thisRef.shown[row], true
}

func (thisRef *objectsPage) remove() {
	o, ok := thisRef.selected()
	if !ok {
		return
	}
	widgets.Confirm(thisRef.t.app, "Delete", fmt.Sprintf("Delete %s %q?", o.Kind, o.Name), []string{"Cancel", "Delete"}, func(choice int) {
		if choice != 1 {
			return
		}
		thisRef.t.call(func(ctx context.Context) error {
			err := thisRef.t.pbx.Config.Delete(ctx, o.ID)
			if errors.Is(err, pbxapi.ErrInUse) {
				thisRef.t.app.Do(thisRef.usedBy)
				return fmt.Errorf("%s %q is in use", o.Kind, o.Name)
			}
			return err
		})
	}, widgets.DefaultButton(0))
}

func (thisRef *objectsPage) usedBy() {
	o, ok := thisRef.selected()
	if !ok {
		return
	}
	thisRef.t.call(func(ctx context.Context) error {
		users, err := thisRef.t.pbx.Config.UsedBy(ctx, o.ID)
		if err != nil {
			return err
		}
		thisRef.t.app.Do(func() {
			lines := []string{}
			for _, user := range users {
				lines = append(lines, "• "+user.Kind+" "+user.Name)
			}
			if len(lines) == 0 {
				lines = append(lines, "Nothing points at it.")
			}
			widgets.Alert(thisRef.t.app, "Used by: "+o.Name, strings.Join(lines, "\n"), nil)
		})
		return nil
	})
}
