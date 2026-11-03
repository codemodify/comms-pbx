package main

import (
	"context"

	"github.com/codemodify/comms-pbx/pbxapi"
	ui "goframework.io/terminal-ui"
	widgets "goframework.io/terminal-ui-widgets"
)

// mePage is the caller's own: their extension's do not disturb and
// forwarding, their voicemail PIN, their password.
type mePage struct {
	t         *tui
	extension pbxapi.Object
	voicemail pbxapi.Object
	form      *widgets.Form
	label     *widgets.Label
}

func newMe(t *tui) page {
	p := &mePage{t: t, label: widgets.NewLabel("")}
	p.form = widgets.NewForm()
	p.form.SetLabelWidth(22)
	dnd := widgets.NewSwitchField("calls go where a busy line's go")
	p.form.AddField("dnd", "Do not disturb", dnd)
	p.form.AddField("forwardAlways", "Forward all calls to", widgets.NewTextField("a number; empty for none"))
	p.form.AddField("forwardBusy", "Forward when busy", widgets.NewTextField(""))
	p.form.AddField("forwardNoAnswer", "Forward unanswered", widgets.NewTextField(""))
	p.form.AddField("pin", "Voicemail PIN", widgets.NewPasswordField("4 to 10 digits"))
	p.form.SetButtons("Save", "")
	p.form.OnSubmit(p.save)
	password := widgets.NewButton("Change password…", p.changePassword)
	column := ui.Column(p.label, p.form, password)
	column.SetPadding(ui.Symmetric(1, 2))
	column.SetHeight(ui.Fill(1))
	return page{title: "Me", widget: column, refresh: p.refresh, focus: dnd}
}

func (thisRef *mePage) refresh() {
	thisRef.t.call(func(ctx context.Context) error {
		objects, err := thisRef.t.pbx.Config.List(ctx, pbxapi.ObjectQuery{TenantID: thisRef.t.tenant.ID})
		if err != nil {
			return err
		}
		var extension, voicemail pbxapi.Object
		for _, o := range objects {
			if o.Kind == pbxapi.KindExtension && o.Extension.UserID == thisRef.t.me.User.ID && extension.ID == "" {
				extension = o
			}
		}
		for _, o := range objects {
			if extension.ID != "" && o.ID == extension.Extension.VoicemailID {
				voicemail = o
			}
		}
		thisRef.t.app.Do(func() {
			thisRef.extension, thisRef.voicemail = extension, voicemail
			if extension.ID == "" {
				thisRef.label.SetText("You have no extension yet.")
				thisRef.form.SetHidden(true)
				return
			}
			thisRef.form.SetHidden(false)
			thisRef.label.SetText("Extension " + extension.Number + " · " + extension.Name)
			e := extension.Extension
			values := map[string]any{"dnd": e.DND, "forwardAlways": e.ForwardAlways, "forwardBusy": e.ForwardBusy, "forwardNoAnswer": e.ForwardNoAnswer, "pin": ""}
			if voicemail.ID != "" {
				values["pin"] = voicemail.Voicemail.PIN
			}
			thisRef.form.SetValues(values)
		})
		return nil
	})
}

func (thisRef *mePage) save(values map[string]any) {
	extension, voicemail := thisRef.extension, thisRef.voicemail
	if extension.ID == "" {
		return
	}
	e := *extension.Extension
	e.DND = values["dnd"].(bool)
	e.ForwardAlways, e.ForwardBusy, e.ForwardNoAnswer = values["forwardAlways"].(string), values["forwardBusy"].(string), values["forwardNoAnswer"].(string)
	extension.Extension = &e
	pin := values["pin"].(string)
	thisRef.t.call(func(ctx context.Context) error {
		if _, err := thisRef.t.pbx.Config.Put(ctx, extension); err != nil {
			return err
		}
		if voicemail.ID != "" && pin != voicemail.Voicemail.PIN {
			v := *voicemail.Voicemail
			v.PIN = pin
			voicemail.Voicemail = &v
			if _, err := thisRef.t.pbx.Config.Put(ctx, voicemail); err != nil {
				return err
			}
		}
		thisRef.t.app.Do(func() { widgets.Notify(thisRef.t.app, "Saved", widgets.Success) })
		return nil
	})
}

func (thisRef *mePage) changePassword() {
	form := widgets.NewForm()
	form.AddField("old", "Current password", widgets.NewPasswordField("")).Required()
	form.AddField("new", "New password", widgets.NewPasswordField("10 characters at least")).Required()
	form.OnSubmit(func(values map[string]any) {
		thisRef.t.call(func(ctx context.Context) error {
			err := thisRef.t.pbx.Session.ChangePassword(ctx, pbxapi.ChangePasswordInput{Old: values["old"].(string), New: values["new"].(string)})
			if err == nil {
				thisRef.t.app.Do(func() { widgets.Notify(thisRef.t.app, "Password changed; your other sessions ended", widgets.Success) })
			}
			return err
		})
	})
	widgets.ShowForm(thisRef.t.app, "Change password", form)
}
