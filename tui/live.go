package main

import (
	"context"
	"strings"
	"time"

	"github.com/codemodify/comms-pbx/internal/link"
	"github.com/codemodify/comms-pbx/pbxapi"
	ui "goframework.io/terminal-ui"
	widgets "goframework.io/terminal-ui-widgets"
)

// newCalls is the call records: the tenant's for staff, a user's own.
func newCalls(t *tui) page {
	var calls []pbxapi.CallRecord
	table := widgets.NewTable([]widgets.Column{{Title: "When", Width: ui.Cells(19)}, {Title: "", Width: ui.Cells(9)},
		{Title: "From → To", Width: ui.Fill(2)}, {Title: "Ended", Width: ui.Cells(10)}, {Title: "Talked", Width: ui.Cells(8)}, {Title: "", Width: ui.Fill(2)}}, 0,
		func(row, column int) string {
			if row >= len(calls) {
				return ""
			}
			c := calls[row]
			switch column {
			case 0:
				return c.Started.Local().Format(time.DateTime)
			case 1:
				return c.Direction
			case 2:
				return c.From + " → " + c.To
			case 3:
				return c.End
			case 4:
				if !c.Answered.IsZero() && !c.Ended.IsZero() {
					return c.Ended.Sub(c.Answered).Round(time.Second).String()
				}
				return ""
			}
			return c.Detail
		})
	table.SetHeight(ui.Fill(1))
	table.SetBorder(true, "Calls")
	table.OnActivate(func(row int) {
		if row >= len(calls) {
			return
		}
		id := calls[row].ID
		t.call(func(ctx context.Context) error {
			call, err := t.pbx.Calls.Get(ctx, id)
			if err != nil {
				return err
			}
			lines := []string{}
			for _, e := range call.Events {
				lines = append(lines, e.At.Local().Format("15:04:05")+"  "+e.Kind+" "+e.Name+": "+e.Detail)
			}
			t.app.Do(func() { widgets.Alert(t.app, call.From+" → "+call.To, strings.Join(lines, "\n"), nil) })
			return nil
		})
	})
	refresh := func() {
		tenantID := t.tenant.ID
		if tenantID == "" {
			return
		}
		t.call(func(ctx context.Context) error {
			list, err := t.pbx.Calls.List(ctx, pbxapi.CallQuery{TenantID: tenantID, Limit: 500})
			if err != nil {
				return err
			}
			t.app.Do(func() {
				calls = list
				table.SetCount(len(list))
				if len(list) == 0 {
					table.SetBorder(true, "Calls: none yet")
				} else {
					table.SetBorder(true, "Calls")
				}
				table.Invalidate()
			})
			return nil
		})
	}
	return page{title: "Calls", widget: table, refresh: refresh, focus: table}
}

// newPhones is where the tenant's devices are registered.
func newPhones(t *tui) page {
	var registrations []pbxapi.Registration
	names := map[string]string{}
	table := widgets.NewTable([]widgets.Column{{Title: "Device", Width: ui.Fill(2)}, {Title: "From", Width: ui.Fill(1)},
		{Title: "", Width: ui.Cells(5)}, {Title: "Phone", Width: ui.Fill(2)}, {Title: "Answers", Width: ui.Cells(10)}, {Title: "Until", Width: ui.Cells(9)}}, 0,
		func(row, column int) string {
			if row >= len(registrations) {
				return ""
			}
			r := registrations[row]
			switch column {
			case 0:
				return names[r.DeviceID]
			case 1:
				return r.Source
			case 2:
				return r.Transport
			case 3:
				return r.UserAgent
			case 4:
				return link.Reach(r)
			}
			return r.Expires.Local().Format(time.TimeOnly)
		})
	table.SetHeight(ui.Fill(1))
	table.SetBorder(true, "Phones")
	refresh := func() {
		tenantID := t.tenant.ID
		if tenantID == "" {
			return
		}
		t.call(func(ctx context.Context) error {
			list, err := t.pbx.Live.Registrations(ctx, tenantID)
			if err != nil {
				return err
			}
			devices, err := t.pbx.Config.List(ctx, pbxapi.ObjectQuery{TenantID: tenantID, Kind: pbxapi.KindDevice})
			if err != nil {
				return err
			}
			t.app.Do(func() {
				registrations = list
				for _, d := range devices {
					names[d.ID] = d.Name
				}
				table.SetCount(len(list))
				if len(list) == 0 {
					table.SetBorder(true, "Phones: none registered")
				} else {
					table.SetBorder(true, "Phones")
				}
				table.Invalidate()
			})
			return nil
		})
	}
	return page{title: "Phones", widget: table, refresh: refresh, focus: table}
}
