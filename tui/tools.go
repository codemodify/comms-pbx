package main

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/codemodify/comms-pbx/pbxapi"
	ui "goframework.io/terminal-ui"
	widgets "goframework.io/terminal-ui-widgets"
)

// checkPage is what is wrong or odd in the tenant's call flow.
type checkPage struct {
	t        *tui
	table    *widgets.Table
	problems []pbxapi.Problem
}

func newCheck(t *tui) page {
	p := &checkPage{t: t}
	p.table = widgets.NewTable([]widgets.Column{{Title: "", Width: ui.Cells(8)}, {Title: "Problem", Width: ui.Fill(1)}}, 0,
		func(row, column int) string {
			if row >= len(p.problems) {
				return ""
			}
			if column == 0 {
				return p.problems[row].Severity
			}
			return p.problems[row].Message
		})
	p.table.SetCellStyle(func(row, column int, style ui.Style) ui.Style {
		if column == 0 && row < len(p.problems) {
			theme := t.app.Theme()
			if p.problems[row].Severity == "error" {
				style.Foreground = theme.Error.Foreground
			} else {
				style.Foreground = theme.Warning.Foreground
			}
		}
		return style
	})
	p.table.SetHeight(ui.Fill(1))
	p.table.SetBorder(true, "Check")
	return page{title: "Check", widget: p.table, refresh: p.refresh}
}

func (thisRef *checkPage) refresh() {
	tenantID := thisRef.t.tenant.ID
	if tenantID == "" {
		return
	}
	thisRef.t.call(func(ctx context.Context) error {
		problems, err := thisRef.t.pbx.Config.Check(ctx, tenantID)
		if err != nil {
			return err
		}
		thisRef.t.app.Do(func() {
			thisRef.problems = problems
			thisRef.table.SetCount(len(problems))
			title := "Check: no problems"
			if len(problems) > 0 {
				title = fmt.Sprintf("Check: %d", len(problems))
			}
			thisRef.table.SetBorder(true, title)
			thisRef.table.Invalidate()
		})
		return nil
	})
}

// tracePage asks what a call would do.
type tracePage struct {
	t     *tui
	form  *widgets.Form
	table *widgets.Table
	trace pbxapi.Trace
}

func newTrace(t *tui) page {
	p := &tracePage{t: t}
	p.form = widgets.NewForm()
	p.form.SetLabelWidth(11)
	to := widgets.NewTextField("+12125550100, or a number an extension dials")
	p.form.AddField("to", "To", to).Required()
	p.form.AddField("from", "From", widgets.NewTextField("the caller's number"))
	p.form.AddField("extension", "Extension", widgets.NewTextField("the calling extension's number, for a call from inside"))
	p.form.AddField("at", "At", widgets.NewTextField("2026-12-24 10:00 in your time zone; now when empty"))
	p.form.AddField("digits", "Presses", widgets.NewTextField("what the caller presses at menus: 1,201"))
	p.form.AddField("answer", "Answer", widgets.NewSwitchField("rung phones answer"))
	p.form.SetButtons("Trace", "")
	p.form.OnSubmit(p.run)
	p.table = widgets.NewTable([]widgets.Column{{Title: "", Width: ui.Cells(3)}, {Title: "Where", Width: ui.Cells(14)},
		{Title: "", Width: ui.Fill(1)}, {Title: "What happens", Width: ui.Fill(3)}}, 0, func(row, column int) string {
		if row >= len(p.trace.Steps) {
			return ""
		}
		step := p.trace.Steps[row]
		switch column {
		case 0:
			return fmt.Sprint(row + 1)
		case 1:
			return step.Kind
		case 2:
			return step.Name
		}
		return step.Detail
	})
	p.table.SetHeight(ui.Fill(1))
	p.table.SetBorder(true, "Trace")
	column := ui.Column(p.form, p.table)
	column.SetHeight(ui.Fill(1))
	return page{title: "Trace", widget: column, refresh: func() {}, focus: to}
}

func (thisRef *tracePage) run(values map[string]any) {
	in := pbxapi.TraceInput{TenantID: thisRef.t.tenant.ID, To: strings.TrimSpace(values["to"].(string)),
		From: strings.TrimSpace(values["from"].(string)), Answer: values["answer"].(bool)}
	if at := strings.TrimSpace(values["at"].(string)); at != "" {
		parsed, err := time.ParseInLocation("2006-01-02 15:04", at, time.Local)
		if err != nil {
			widgets.Notify(thisRef.t.app, "At: as 2026-12-24 10:00", widgets.Failure)
			return
		}
		in.At = parsed
	}
	if digits := strings.TrimSpace(values["digits"].(string)); digits != "" {
		for _, d := range strings.Split(digits, ",") {
			in.Digits = append(in.Digits, strings.TrimSpace(d))
		}
	}
	extension := strings.TrimSpace(values["extension"].(string))
	thisRef.t.call(func(ctx context.Context) error {
		if extension != "" {
			extensions, err := thisRef.t.pbx.Config.List(ctx, pbxapi.ObjectQuery{TenantID: in.TenantID, Kind: pbxapi.KindExtension})
			if err != nil {
				return err
			}
			for _, o := range extensions {
				if o.Number == extension {
					in.ExtensionID = o.ID
				}
			}
			if in.ExtensionID == "" {
				return fmt.Errorf("no extension %s", extension)
			}
		}
		trace, err := thisRef.t.pbx.Config.Trace(ctx, in)
		if err != nil {
			return err
		}
		thisRef.t.app.Do(func() {
			thisRef.trace = trace
			thisRef.table.SetCount(len(trace.Steps))
			thisRef.table.SetBorder(true, "Trace: "+trace.End)
			thisRef.table.Invalidate()
		})
		return nil
	})
}
