package main

import (
	"context"
	"strings"
	"time"

	"github.com/codemodify/comms-pbx/internal/link"
	"github.com/codemodify/comms-pbx/pbxapi"
	widgets "goframework.io/desktop-ui-widgets"
)

// newCalls is the call records: the tenant's for staff, a user's own.
func newCalls(g *gui) page {
	var calls []pbxapi.CallRecord
	title := widgets.NewLabel("Calls")
	table := widgets.NewTableView([]widgets.TableColumn{{Title: "When", Width: 160}, {Title: "", Width: 80}, {Title: "From → To", Width: 240},
		{Title: "Ended", Width: 100}, {Title: "Talked", Width: 70}, {Title: ""}}, 0, func(row, col int) string {
		if row >= len(calls) {
			return ""
		}
		c := calls[row]
		talked := ""
		if !c.Answered.IsZero() && !c.Ended.IsZero() {
			talked = c.Ended.Sub(c.Answered).Round(time.Second).String()
		}
		return [...]string{c.Started.Local().Format(time.DateTime), c.Direction, c.From + " → " + c.To, c.End, talked, c.Detail}[col]
	}, nil)
	table.OnActivate = func(row int) {
		if row < 0 || row >= len(calls) {
			return
		}
		id := calls[row].ID
		g.call(func(ctx context.Context) error {
			call, err := g.pbx.Calls.Get(ctx, id)
			if err != nil {
				return err
			}
			lines := []string{}
			for _, e := range call.Events {
				lines = append(lines, e.At.Local().Format("15:04:05")+"  "+e.Kind+" "+e.Name+": "+e.Detail)
			}
			g.post(func() { widgets.Info(g.window.Content(), call.From+" → "+call.To, strings.Join(lines, "\n"), nil) })
			return nil
		})
	}
	refresh := func() {
		tenantID := g.tenant.ID
		if tenantID == "" {
			return
		}
		g.call(func(ctx context.Context) error {
			list, err := g.pbx.Calls.List(ctx, pbxapi.CallQuery{TenantID: tenantID, Limit: 500})
			if err != nil {
				return err
			}
			g.post(func() {
				calls = list
				table.RowCount = len(list)
				table.Invalidate()
				if len(list) == 0 {
					title.SetText("Calls: none yet")
				} else {
					title.SetText("Calls")
				}
			})
			return nil
		})
	}
	return page{title: "Calls", content: column(title, table), refresh: refresh}
}

// newPhones is where the tenant's devices are registered.
func newPhones(g *gui) page {
	var registrations []pbxapi.Registration
	names := map[string]string{}
	title := widgets.NewLabel("Phones")
	table := widgets.NewTableView(columns("Device", "From", "", "Phone", "Answers", "Until"), 0, func(row, col int) string {
		if row >= len(registrations) {
			return ""
		}
		r := registrations[row]
		return [...]string{names[r.DeviceID], r.Source, r.Transport, r.UserAgent, link.Reach(r), r.Expires.Local().Format(time.TimeOnly)}[col]
	}, nil)
	refresh := func() {
		tenantID := g.tenant.ID
		if tenantID == "" {
			return
		}
		g.call(func(ctx context.Context) error {
			list, err := g.pbx.Live.Registrations(ctx, tenantID)
			if err != nil {
				return err
			}
			devices, err := g.pbx.Config.List(ctx, pbxapi.ObjectQuery{TenantID: tenantID, Kind: pbxapi.KindDevice})
			if err != nil {
				return err
			}
			g.post(func() {
				registrations = list
				for _, d := range devices {
					names[d.ID] = d.Name
				}
				table.RowCount = len(list)
				table.Invalidate()
				if len(list) == 0 {
					title.SetText("Phones: none registered")
				} else {
					title.SetText("Phones")
				}
			})
			return nil
		})
	}
	return page{title: "Phones", content: column(title, table), refresh: refresh}
}
