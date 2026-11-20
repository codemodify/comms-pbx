package main

import (
	"context"
	"fmt"
	"time"

	"github.com/codemodify/comms-pbx/internal/link"
	"github.com/codemodify/comms-pbx/pbxapi"
	ui "goframework.io/terminal-ui"
	widgets "goframework.io/terminal-ui-widgets"
)

var roles = []string{pbxapi.RoleUser, pbxapi.RoleOperator, pbxapi.RoleAdmin}

// usersPage is the tenant's users (or, for a provider with no tenant
// chosen, the providers).
type usersPage struct {
	t     *tui
	table *widgets.Table
	users []pbxapi.User
}

func newUsers(t *tui) page {
	p := &usersPage{t: t}
	p.table = widgets.NewTable([]widgets.Column{
		{Title: "User", Width: ui.Fill(1)}, {Title: "Role", Width: ui.Cells(10)}, {Title: "Name", Width: ui.Fill(2)},
		{Title: "E-mail", Width: ui.Fill(2)}, {Title: "", Width: ui.Cells(9)},
	}, 0, func(row, column int) string {
		if row >= len(p.users) {
			return ""
		}
		u := p.users[row]
		switch column {
		case 0:
			return u.Username
		case 1:
			return u.Role
		case 2:
			return u.DisplayName
		case 3:
			return u.Email
		}
		if u.Disabled {
			return "disabled"
		}
		return ""
	})
	p.table.SetHeight(ui.Fill(1))
	p.table.SetBorder(true, "Users")
	if t.me.Role == pbxapi.RoleProvider || t.me.Role == pbxapi.RoleAdmin {
		p.table.AddCommand(ui.Command{Name: "user.new", Title: "New", Keys: []string{"n", "insert"}, Run: p.create})
		p.table.AddCommand(ui.Command{Name: "user.password", Title: "Password", Keys: []string{"p"}, Run: p.password})
		p.table.AddCommand(ui.Command{Name: "user.delete", Title: "Delete", Keys: []string{"delete"}, Run: p.remove})
		p.table.OnActivate(func(int) { p.edit() })
	}
	return page{title: "Users", widget: p.table, refresh: p.refresh}
}

func (thisRef *usersPage) refresh() {
	tenantID := thisRef.t.tenant.ID
	thisRef.t.call(func(ctx context.Context) error {
		users, err := thisRef.t.pbx.Users.List(ctx, tenantID)
		if err != nil {
			return err
		}
		thisRef.t.app.Do(func() {
			thisRef.users = users
			thisRef.table.SetCount(len(users))
			title := "Users of " + thisRef.t.tenant.Slug
			if tenantID == "" {
				title = "Providers"
			}
			thisRef.table.SetBorder(true, title)
			thisRef.table.Invalidate()
		})
		return nil
	})
}

func (thisRef *usersPage) selected() (pbxapi.User, bool) {
	row := thisRef.table.Selected()
	if row < 0 || row >= len(thisRef.users) {
		return pbxapi.User{}, false
	}
	return thisRef.users[row], true
}

func (thisRef *usersPage) create() {
	tenantID := thisRef.t.tenant.ID
	form := widgets.NewForm()
	form.AddField("username", "User name", widgets.NewTextField("alice")).Required()
	form.AddField("name", "Name", widgets.NewTextField("Alice Smith"))
	form.AddField("email", "E-mail", widgets.NewTextField("alice@example.com"))
	choices := roles
	if tenantID == "" {
		choices = []string{pbxapi.RoleProvider}
	}
	form.AddField("role", "Role", widgets.NewSelectField(choices...)).Required()
	form.AddField("password", "Password", widgets.NewPasswordField("10 characters at least")).Required()
	form.OnSubmit(func(values map[string]any) {
		in := pbxapi.UserInput{TenantID: tenantID, Username: values["username"].(string), DisplayName: values["name"].(string),
			Email: values["email"].(string), Role: fmt.Sprint(values["role"]), Password: values["password"].(string)}
		thisRef.t.call(func(ctx context.Context) error {
			_, err := thisRef.t.pbx.Users.Create(ctx, in)
			return err
		})
	})
	widgets.ShowForm(thisRef.t.app, "New user", form)
}

func (thisRef *usersPage) edit() {
	user, ok := thisRef.selected()
	if !ok {
		return
	}
	form := widgets.NewForm()
	form.AddField("name", "Name", widgets.NewTextField(""))
	form.AddField("email", "E-mail", widgets.NewTextField(""))
	choices := roles
	if user.TenantID == "" {
		choices = []string{pbxapi.RoleProvider}
	}
	form.AddField("role", "Role", widgets.NewSelectField(choices...))
	form.AddField("disabled", "Disabled", widgets.NewSwitchField("cannot sign in"))
	form.SetValues(map[string]any{"name": user.DisplayName, "email": user.Email, "role": user.Role, "disabled": user.Disabled})
	form.OnSubmit(func(values map[string]any) {
		user.DisplayName, user.Email = values["name"].(string), values["email"].(string)
		user.Role, user.Disabled = fmt.Sprint(values["role"]), values["disabled"].(bool)
		thisRef.t.call(func(ctx context.Context) error {
			_, err := thisRef.t.pbx.Users.Update(ctx, user)
			return err
		})
	})
	widgets.ShowForm(thisRef.t.app, "User "+user.Username, form)
}

func (thisRef *usersPage) password() {
	user, ok := thisRef.selected()
	if !ok {
		return
	}
	form := widgets.NewForm()
	form.AddField("password", "New password", widgets.NewPasswordField("10 characters at least")).Required()
	form.OnSubmit(func(values map[string]any) {
		thisRef.t.call(func(ctx context.Context) error {
			err := thisRef.t.pbx.Users.SetPassword(ctx, pbxapi.PasswordInput{UserID: user.ID, Password: values["password"].(string)})
			if err == nil {
				thisRef.t.app.Do(func() {
					widgets.Notify(thisRef.t.app, user.Username+"'s password set; their sessions ended", widgets.Success)
				})
			}
			return err
		})
	})
	widgets.ShowForm(thisRef.t.app, "Password of "+user.Username, form)
}

func (thisRef *usersPage) remove() {
	user, ok := thisRef.selected()
	if !ok {
		return
	}
	widgets.Confirm(thisRef.t.app, "Delete", "Delete user "+user.Username+"?", []string{"Cancel", "Delete"}, func(choice int) {
		if choice == 1 {
			thisRef.t.call(func(ctx context.Context) error { return thisRef.t.pbx.Users.Delete(ctx, user.ID) })
		}
	}, widgets.DefaultButton(0))
}

// tenantsPage is the install's tenants, for providers.
type tenantsPage struct {
	t           *tui
	table       *widgets.Table
	tenants     []pbxapi.Tenant
	assignments []pbxapi.Assignment
}

func newTenants(t *tui) page {
	p := &tenantsPage{t: t}
	p.table = widgets.NewTable([]widgets.Column{
		{Title: "Slug", Width: ui.Fill(1)}, {Title: "Name", Width: ui.Fill(2)}, {Title: "Numbers and phones", Width: ui.Fill(3)},
		{Title: "Created", Width: ui.Cells(17)}, {Title: "", Width: ui.Cells(9)},
	}, 0, func(row, column int) string {
		if row >= len(p.tenants) {
			return ""
		}
		tenant := p.tenants[row]
		switch column {
		case 0:
			return tenant.Slug
		case 1:
			return tenant.Name
		case 2:
			return link.Assigned(p.assignments, tenant.ID)
		case 3:
			return tenant.Created.Local().Format("2006-01-02 15:04")
		}
		if tenant.Disabled {
			return "disabled"
		}
		return ""
	})
	p.table.SetHeight(ui.Fill(1))
	p.table.SetBorder(true, "Tenants")
	p.table.AddCommand(ui.Command{Name: "tenant.new", Title: "New", Keys: []string{"n", "insert"}, Run: p.create})
	p.table.AddCommand(ui.Command{Name: "tenant.assign", Title: "Numbers", Keys: []string{"a"}, Run: p.assign})
	p.table.AddCommand(ui.Command{Name: "tenant.delete", Title: "Delete", Keys: []string{"delete"}, Run: p.remove})
	p.table.OnActivate(func(int) { p.edit() })
	return page{title: "Tenants", widget: p.table, refresh: p.refresh}
}

func (thisRef *tenantsPage) refresh() {
	thisRef.t.call(func(ctx context.Context) error {
		tenants, err := thisRef.t.pbx.Tenants.List(ctx)
		if err != nil {
			return err
		}
		assignments, err := thisRef.t.pbx.Tenants.Assignments(ctx, "")
		if err != nil {
			return err
		}
		thisRef.t.app.Do(func() {
			thisRef.tenants, thisRef.assignments = tenants, assignments
			thisRef.table.SetCount(len(tenants))
			thisRef.table.Invalidate()
		})
		return nil
	})
}

func (thisRef *tenantsPage) create() {
	form := widgets.NewForm()
	form.AddField("slug", "Slug", widgets.NewTextField("acme")).Required().Help("its short name: in logins (alice@acme) and SIP domains")
	form.AddField("name", "Name", widgets.NewTextField("Acme Inc.")).Required()
	form.OnSubmit(func(values map[string]any) {
		thisRef.t.call(func(ctx context.Context) error {
			_, err := thisRef.t.pbx.Tenants.Create(ctx, pbxapi.TenantInput{Slug: values["slug"].(string), Name: values["name"].(string)})
			return err
		})
	})
	widgets.ShowForm(thisRef.t.app, "New tenant", form)
}

func (thisRef *tenantsPage) edit() {
	row := thisRef.table.Selected()
	if row < 0 || row >= len(thisRef.tenants) {
		return
	}
	tenant := thisRef.tenants[row]
	form := widgets.NewForm()
	form.AddField("name", "Name", widgets.NewTextField("")).Required()
	form.AddField("disabled", "Disabled", widgets.NewSwitchField("its users cannot sign in"))
	form.SetValues(map[string]any{"name": tenant.Name, "disabled": tenant.Disabled})
	form.OnSubmit(func(values map[string]any) {
		tenant.Name, tenant.Disabled = values["name"].(string), values["disabled"].(bool)
		thisRef.t.call(func(ctx context.Context) error {
			_, err := thisRef.t.pbx.Tenants.Update(ctx, tenant)
			return err
		})
	})
	widgets.ShowForm(thisRef.t.app, "Tenant "+tenant.Slug, form)
}

// assign hands the selected tenant DIDs and desk phones' MACs, or takes
// them back: what its admins may route and provision.
func (thisRef *tenantsPage) assign() {
	row := thisRef.table.Selected()
	if row < 0 || row >= len(thisRef.tenants) {
		return
	}
	tenant := thisRef.tenants[row]
	form := widgets.NewForm()
	form.AddField("has", "Assigned", widgets.NewReadOnlyField(link.Assigned(thisRef.assignments, tenant.ID)))
	form.AddField("did", "Assign DIDs", widgets.NewTextField("+12125550100..199, +13105550000"))
	form.AddField("mac", "Assign MACs", widgets.NewTextField("0004f2aabbcc")).Help("the desk phones shipped to it")
	form.AddField("undid", "Take back DIDs", widgets.NewTextField(""))
	form.AddField("unmac", "Take back MACs", widgets.NewTextField("")).Help("each must be let go of first: no DID or phone of the tenant's on it")
	form.OnSubmit(func(values map[string]any) {
		thisRef.t.call(func(ctx context.Context) error {
			return link.Assign(ctx, thisRef.t.pbx.Tenants, tenant.ID, values["did"].(string), values["mac"].(string), values["undid"].(string), values["unmac"].(string))
		})
	})
	widgets.ShowForm(thisRef.t.app, "Numbers and phones of "+tenant.Slug, form)
}

func (thisRef *tenantsPage) remove() {
	row := thisRef.table.Selected()
	if row < 0 || row >= len(thisRef.tenants) {
		return
	}
	tenant := thisRef.tenants[row]
	widgets.Confirm(thisRef.t.app, "Delete", fmt.Sprintf("Delete tenant %s and everything it owns: its users, numbers, extensions, routes?", tenant.Slug),
		[]string{"Cancel", "Delete " + tenant.Slug}, func(choice int) {
			if choice == 1 {
				thisRef.t.call(func(ctx context.Context) error { return thisRef.t.pbx.Tenants.Delete(ctx, tenant.ID) })
			}
		}, widgets.DefaultButton(0))
}

// auditPage is the log of changes.
type auditPage struct {
	t       *tui
	table   *widgets.Table
	entries []pbxapi.AuditEntry
}

func newAudit(t *tui) page {
	p := &auditPage{t: t}
	p.table = widgets.NewTable([]widgets.Column{
		{Title: "When", Width: ui.Cells(19)}, {Title: "Who", Width: ui.Fill(1)}, {Title: "Did", Width: ui.Cells(16)},
		{Title: "To", Width: ui.Fill(2)}, {Title: "", Width: ui.Fill(2)},
	}, 0, func(row, column int) string {
		if row >= len(p.entries) {
			return ""
		}
		e := p.entries[row]
		switch column {
		case 0:
			return e.At.Local().Format(time.DateTime)
		case 1:
			return e.Actor
		case 2:
			return e.Action
		case 3:
			return e.Object
		}
		return e.Detail
	})
	p.table.SetHeight(ui.Fill(1))
	p.table.SetBorder(true, "Audit")
	return page{title: "Audit", widget: p.table, refresh: p.refresh}
}

func (thisRef *auditPage) refresh() {
	query := pbxapi.AuditQuery{TenantID: thisRef.t.tenant.ID, Limit: 500}
	if thisRef.t.me.Role == pbxapi.RoleProvider {
		query.TenantID = "" // everything
	}
	thisRef.t.call(func(ctx context.Context) error {
		entries, err := thisRef.t.pbx.Audit.List(ctx, query)
		if err != nil {
			return err
		}
		thisRef.t.app.Do(func() {
			thisRef.entries = entries
			thisRef.table.SetCount(len(entries))
			thisRef.table.Invalidate()
		})
		return nil
	})
}
