package main

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/codemodify/comms-pbx/internal/link"
	"github.com/codemodify/comms-pbx/pbxapi"
	widgets "goframework.io/desktop-ui-widgets"
)

// newVoicemail is the voicemail messages the caller may see: staff every
// box of the tenant, users their own. Playing them waits for the GUI's
// softphone (system-audio); here they are marked heard and deleted.
func newVoicemail(g *gui) page {
	var messages []pbxapi.Message
	boxes := map[string]string{}
	title := widgets.NewLabel("Voicemail")
	table := widgets.NewTableView(columns("Box", "From", "When", "Length", ""), 0, func(row, col int) string {
		if row >= len(messages) {
			return ""
		}
		m := messages[row]
		state := ""
		if m.New {
			state = "new"
		}
		return [...]string{boxes[m.BoxID], m.From, m.At.Local().Format("2006-01-02 15:04"), link.Length(m.Seconds), state}[col]
	}, nil)
	refresh := func() {
		tenantID := g.tenant.ID
		if tenantID == "" {
			return
		}
		g.call(func(ctx context.Context) error {
			list, err := g.pbx.Calls.Messages(ctx, pbxapi.MessageQuery{TenantID: tenantID})
			if err != nil {
				return err
			}
			objects, err := g.pbx.Config.List(ctx, pbxapi.ObjectQuery{TenantID: tenantID, Kind: pbxapi.KindVoicemail})
			if err != nil && !strings.Contains(err.Error(), "forbidden") {
				return err
			}
			g.post(func() {
				messages = list
				for _, b := range objects {
					boxes[b.ID] = b.Name
				}
				fresh := 0
				for _, m := range list {
					if m.New {
						fresh++
					}
				}
				table.RowCount = len(list)
				table.Invalidate()
				switch {
				case len(list) == 0:
					title.SetText("Voicemail: no messages")
				case fresh > 0:
					title.SetText(fmt.Sprintf("Voicemail: %d new", fresh))
				default:
					title.SetText("Voicemail")
				}
			})
			return nil
		})
	}
	selected := func() (pbxapi.Message, pbxapi.MessageRef, bool) {
		row := table.Selected
		if row < 0 || row >= len(messages) {
			return pbxapi.Message{}, pbxapi.MessageRef{}, false
		}
		m := messages[row]
		return m, pbxapi.MessageRef{TenantID: g.tenant.ID, BoxID: m.BoxID, ID: m.ID}, true
	}
	heard := func() {
		if m, ref, ok := selected(); ok && m.New {
			g.call(func(ctx context.Context) error { return g.pbx.Calls.Heard(ctx, ref) })
		}
	}
	remove := func() {
		m, ref, ok := selected()
		if !ok {
			return
		}
		g.dialog("Delete", widgets.NewLabel("Delete the message from "+m.From+" of "+m.At.Local().Format(time.DateTime)+"?"),
			action{title: "Cancel", role: widgets.RoleReject},
			action{title: "Delete", role: widgets.RoleDestructive, run: g.later(func(ctx context.Context) error { return g.pbx.Calls.DeleteMessage(ctx, ref) })})
	}
	header := toolbar("", widgets.NewButton("Heard", heard), widgets.NewButton("Delete", remove))
	return page{title: "Voicemail", content: column(widgets.NewColumn(title, header).WithGap(4), table), refresh: refresh}
}

// newTrunks is how the tenant's trunks stand.
func newTrunks(g *gui) page {
	var states []pbxapi.TrunkStatus
	names := map[string]string{}
	title := widgets.NewLabel("Trunks")
	table := widgets.NewTableView(columns("Trunk", "State", "", "From"), 0, func(row, col int) string {
		if row >= len(states) {
			return ""
		}
		s := states[row]
		return [...]string{names[s.TrunkID], s.State, s.Detail, strings.Join(s.Addresses, ", ")}[col]
	}, nil)
	refresh := func() {
		tenantID := g.tenant.ID
		if tenantID == "" {
			return
		}
		g.call(func(ctx context.Context) error {
			list, err := g.pbx.Live.Trunks(ctx, tenantID)
			if err != nil {
				return err
			}
			trunks, err := g.pbx.Config.List(ctx, pbxapi.ObjectQuery{TenantID: tenantID, Kind: pbxapi.KindTrunk})
			if err != nil {
				return err
			}
			g.post(func() {
				states = list
				for _, o := range trunks {
					names[o.ID] = o.Name
				}
				table.RowCount = len(list)
				table.Invalidate()
				if len(list) == 0 {
					title.SetText("Trunks: none enabled")
				} else {
					title.SetText("Trunks")
				}
			})
			return nil
		})
	}
	return page{title: "Trunks", content: column(title, table), refresh: refresh}
}
