package service_test

import (
	"context"
	"maps"
	"testing"
	"time"

	"github.com/codemodify/comms-pbx/pbxapi"
	client "goframework.io/app-plugin/client"
)

// follower keeps the values of one state a client takes.
type follower chan pbxapi.Versions

func follow(state string, values follower) client.Part {
	return client.OnState(state, func(_ context.Context, versions pbxapi.Versions) { values <- versions })
}

func (thisRef follower) next(t *testing.T, who string) pbxapi.Versions {
	t.Helper()
	select {
	case versions := <-thisRef:
		return versions
	case <-time.After(5 * time.Second):
		t.Fatalf("%s heard nothing", who)
		return nil
	}
}

// none says that nothing more came within a moment.
func (thisRef follower) none(t *testing.T, who string) {
	t.Helper()
	select {
	case versions := <-thisRef:
		t.Fatalf("%s heard %v", who, versions)
	case <-time.After(200 * time.Millisecond):
	}
}

// TestStatesReachOnlyThoseWhoMaySeeThem: each client's own value of each
// state (R13), at its connection then at each change it may see: an admin
// the tenant's users and phones, a user their own account and no phones, a
// provider every tenant's; a burst of changes ends at the newest version.
func TestStatesReachOnlyThoseWhoMaySeeThem(t *testing.T) {
	ctx := context.Background()
	pbx := start(t)
	local := must(connect(t, pbx.socket, ""))
	acme := must(local.tenants.Create(ctx, pbxapi.TenantInput{Slug: "acme", Name: "Acme"}))
	globex := must(local.tenants.Create(ctx, pbxapi.TenantInput{Slug: "globex", Name: "Globex"}))
	must(local.users.Create(ctx, pbxapi.UserInput{TenantID: acme.ID, Username: "alice", Role: pbxapi.RoleAdmin, Password: password}))
	bob := must(local.users.Create(ctx, pbxapi.UserInput{TenantID: acme.ID, Username: "bob", Role: pbxapi.RoleUser, Password: password}))
	anonymous := must(connect(t, pbx.network, ""))
	aliceToken := must(anonymous.auth.SignIn(ctx, pbxapi.SignInInput{Login: "alice@acme", Password: password})).Token
	bobToken := must(anonymous.auth.SignIn(ctx, pbxapi.SignInInput{Login: "bob@acme", Password: password})).Token

	aliceUsers, alicePhones := make(follower, 64), make(follower, 64)
	must(connect(t, pbx.network, aliceToken, follow(pbxapi.UsersState, aliceUsers), follow(pbxapi.RegistrationsState, alicePhones)))
	bobUsers, bobPhones := make(follower, 64), make(follower, 64)
	must(connect(t, pbx.network, bobToken, follow(pbxapi.UsersState, bobUsers), follow(pbxapi.RegistrationsState, bobPhones)))
	providerUsers := make(follower, 64)
	must(connect(t, pbx.socket, "", follow(pbxapi.UsersState, providerUsers)))

	// the snapshots: what Connected set
	aliceAt := aliceUsers.next(t, "alice's users")
	if len(aliceAt) != 1 || aliceAt[acme.ID] == 0 {
		t.Fatalf("alice's users at first: %v, want acme's alone", aliceAt)
	}
	if phones := alicePhones.next(t, "alice's phones"); len(phones) != 1 || phones[acme.ID] == 0 {
		t.Fatalf("alice's phones at first: %v", phones)
	}
	bobAt := bobUsers.next(t, "bob's users")
	if len(bobAt) != 1 || bobAt[acme.ID] == 0 {
		t.Fatalf("bob's users at first: %v", bobAt)
	}
	if phones := bobPhones.next(t, "bob's phones"); len(phones) != 0 {
		t.Fatalf("bob, a user, sees phones: %v", phones)
	}
	providerAt := providerUsers.next(t, "the provider's users")
	if _, ok := providerAt[""]; !ok || providerAt[acme.ID] == 0 {
		t.Fatalf("the provider's users at first: %v", providerAt)
	}

	// gina in globex: the provider hears, alice does not; carol in acme:
	// alice hears, bob (a user) does not
	must(local.users.Create(ctx, pbxapi.UserInput{TenantID: globex.ID, Username: "gina", Role: pbxapi.RoleUser, Password: password}))
	if versions := providerUsers.next(t, "the provider"); versions[globex.ID] == 0 || versions[acme.ID] != providerAt[acme.ID] {
		t.Fatalf("the provider after gina: %v (before %v)", versions, providerAt)
	}
	must(local.users.Create(ctx, pbxapi.UserInput{TenantID: acme.ID, Username: "carol", Role: pbxapi.RoleUser, Password: password}))
	if versions := aliceUsers.next(t, "alice"); len(versions) != 1 || versions[acme.ID] <= aliceAt[acme.ID] {
		t.Fatalf("alice after carol: %v (before %v); gina's creation reached her?", versions, aliceAt)
	}
	bobUsers.none(t, "bob, after carol")

	// bob's own account changes: he hears
	bob.DisplayName = "Bob B."
	must(local.users.Update(ctx, bob))
	if versions := bobUsers.next(t, "bob"); versions[acme.ID] <= bobAt[acme.ID] {
		t.Fatalf("bob after his own change: %v (before %v)", versions, bobAt)
	}

	// a phone registers in acme: alice hears, bob does not
	svc.RegistrationsChanged(ctx, acme.ID)
	alicePhones.next(t, "alice, a phone registering")
	bobPhones.none(t, "bob, a phone registering")

	// a burst: the newest version comes last, never an older one after it
	for len(aliceUsers) > 0 {
		<-aliceUsers
	}
	var last pbxapi.Versions
	for i := range 50 {
		bob.DisplayName = "Bob " + string(rune('A'+i%26))
		must(local.users.Update(ctx, bob))
	}
	deadline := time.After(5 * time.Second)
	for {
		select {
		case versions := <-aliceUsers:
			if last != nil && versions[acme.ID] < last[acme.ID] {
				t.Fatalf("an older version %v after %v", versions, last)
			}
			last = maps.Clone(versions)
			continue
		case <-time.After(300 * time.Millisecond):
		case <-deadline:
		}
		break
	}
	if last == nil || last[acme.ID] < aliceAt[acme.ID]+52 { // carol, then 50 changes of bob, past the snapshot
		t.Fatalf("alice's users after the burst: %v (at first %v)", last, aliceAt)
	}
}
