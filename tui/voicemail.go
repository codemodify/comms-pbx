package main

import (
	"context"
	"strconv"
	"strings"
	"time"

	"github.com/codemodify/comms-pbx/internal/link"
	"github.com/codemodify/comms-pbx/pbxapi"
	ui "goframework.io/terminal-ui"
	widgets "goframework.io/terminal-ui-widgets"
)

// voicemailPage is the voicemail messages the caller may see: staff every
// box of the tenant, users their own. Playing them waits for the TUI's
// softphone (system-audio); here they are marked heard and deleted.
type voicemailPage struct {
	t        *tui
	table    *widgets.Table
	messages []pbxapi.Message
	boxes    map[string]string // ID: name
}

func newVoicemail(t *tui) page {
	p := &voicemailPage{t: t, boxes: map[string]string{}}
	p.table = widgets.NewTable([]widgets.Column{
		{Title: "Box", Width: ui.Fill(1)}, {Title: "From", Width: ui.Fill(1)}, {Title: "When", Width: ui.Cells(16)},
		{Title: "Length", Width: ui.Cells(7)}, {Title: "", Width: ui.Cells(4)},
	}, 0, func(row, column int) string {
		if row >= len(p.messages) {
			return ""
		}
		m := p.messages[row]
		switch column {
		case 0:
			return p.boxes[m.BoxID]
		case 1:
			return m.From
		case 2:
			return m.At.Local().Format("2006-01-02 15:04")
		case 3:
			return link.Length(m.Seconds)
		}
		if m.New {
			return "new"
		}
		return ""
	})
	p.table.SetHeight(ui.Fill(1))
	p.table.SetBorder(true, "Voicemail")
	p.table.AddCommand(ui.Command{Name: "voicemail.heard", Title: "Heard", Keys: []string{"h"}, Run: p.heard})
	p.table.AddCommand(ui.Command{Name: "voicemail.delete", Title: "Delete", Keys: []string{"delete"}, Run: p.remove})
	return page{title: "Voicemail", widget: p.table, refresh: p.refresh, focus: p.table}
}

func (thisRef *voicemailPage) refresh() {
	tenantID := thisRef.t.tenant.ID
	if tenantID == "" {
		return
	}
	thisRef.t.call(func(ctx context.Context) error {
		messages, err := thisRef.t.pbx.Calls.Messages(ctx, pbxapi.MessageQuery{TenantID: tenantID})
		if err != nil {
			return err
		}
		boxes, err := thisRef.t.pbx.Config.List(ctx, pbxapi.ObjectQuery{TenantID: tenantID, Kind: pbxapi.KindVoicemail})
		if err != nil && !strings.Contains(err.Error(), "forbidden") {
			return err
		}
		thisRef.t.app.Do(func() {
			thisRef.messages = messages
			for _, b := range boxes {
				thisRef.boxes[b.ID] = b.Name
			}
			fresh := 0
			for _, m := range messages {
				if m.New {
					fresh++
				}
			}
			thisRef.table.SetCount(len(messages))
			switch {
			case len(messages) == 0:
				thisRef.table.SetBorder(true, "Voicemail: no messages")
			case fresh > 0:
				thisRef.table.SetBorder(true, "Voicemail: "+strconv.Itoa(fresh)+" new")
			default:
				thisRef.table.SetBorder(true, "Voicemail")
			}
			thisRef.table.Invalidate()
		})
		return nil
	})
}

func (thisRef *voicemailPage) selected() (pbxapi.Message, bool) {
	row := thisRef.table.Selected()
	if row < 0 || row >= len(thisRef.messages) {
		return pbxapi.Message{}, false
	}
	return thisRef.messages[row], true
}

func (thisRef *voicemailPage) ref(m pbxapi.Message) pbxapi.MessageRef {
	return pbxapi.MessageRef{TenantID: thisRef.t.tenant.ID, BoxID: m.BoxID, ID: m.ID}
}

func (thisRef *voicemailPage) heard() {
	if m, ok := thisRef.selected(); ok && m.New {
		thisRef.t.call(func(ctx context.Context) error { return thisRef.t.pbx.Calls.Heard(ctx, thisRef.ref(m)) })
	}
}

func (thisRef *voicemailPage) remove() {
	m, ok := thisRef.selected()
	if !ok {
		return
	}
	widgets.Confirm(thisRef.t.app, "Delete", "Delete the message from "+m.From+" of "+m.At.Local().Format(time.DateTime)+"?", []string{"Cancel", "Delete"}, func(choice int) {
		if choice == 1 {
			thisRef.t.call(func(ctx context.Context) error { return thisRef.t.pbx.Calls.DeleteMessage(ctx, thisRef.ref(m)) })
		}
	}, widgets.DefaultButton(0))
}

// newTrunks is how the tenant's trunks stand.
func newTrunks(t *tui) page {
	var states []pbxapi.TrunkStatus
	names := map[string]string{}
	table := widgets.NewTable([]widgets.Column{{Title: "Trunk", Width: ui.Fill(1)}, {Title: "State", Width: ui.Cells(12)},
		{Title: "", Width: ui.Fill(2)}, {Title: "From", Width: ui.Fill(1)}}, 0,
		func(row, column int) string {
			if row >= len(states) {
				return ""
			}
			s := states[row]
			return [...]string{names[s.TrunkID], s.State, s.Detail, strings.Join(s.Addresses, ", ")}[column]
		})
	table.SetHeight(ui.Fill(1))
	table.SetBorder(true, "Trunks")
	refresh := func() {
		tenantID := t.tenant.ID
		if tenantID == "" {
			return
		}
		t.call(func(ctx context.Context) error {
			list, err := t.pbx.Live.Trunks(ctx, tenantID)
			if err != nil {
				return err
			}
			trunks, err := t.pbx.Config.List(ctx, pbxapi.ObjectQuery{TenantID: tenantID, Kind: pbxapi.KindTrunk})
			if err != nil {
				return err
			}
			t.app.Do(func() {
				states = list
				for _, o := range trunks {
					names[o.ID] = o.Name
				}
				table.SetCount(len(list))
				if len(list) == 0 {
					table.SetBorder(true, "Trunks: none enabled")
				} else {
					table.SetBorder(true, "Trunks")
				}
				table.Invalidate()
			})
			return nil
		})
	}
	return page{title: "Trunks", widget: table, refresh: refresh, focus: table}
}
