package service

import (
	"context"
	"maps"
	"sync"

	"github.com/codemodify/comms-pbx/pbxapi"
	"goframework.io/app-spec/kit/clienthost"
)

// states are the versions behind pbxapi's states (R13): for each state,
// a version for each tenant ("" the install's) and, for UsersState, one
// for each user, which a user sees of their own account. Each client's
// value is its own (clienthost's Client.SetState), holding what it may
// see; set in Connected and again at each change it may see, under lock,
// so that a newer value never goes out before an older one.
type states struct {
	lock     sync.Mutex
	base     uint64                       // where versions start: pbxd's start, in microseconds
	versions map[string]map[string]uint64 // state → tenant → version
	own      map[string]uint64            // user → the version of their own account
}

func newStates(base uint64) *states {
	return &states{base: base, versions: map[string]map[string]uint64{}, own: map[string]uint64{}}
}

// bumpLocked moves the version of key in versions on.
func (thisRef *states) bumpLocked(versions map[string]uint64, key string) {
	versions[key] = max(versions[key], thisRef.base) + 1
}

// valueLocked is what p may see of state.
func (thisRef *states) valueLocked(p principal, state string) pbxapi.Versions {
	versions := thisRef.versions[state]
	version := func(versions map[string]uint64, key string) uint64 {
		if v, ok := versions[key]; ok {
			return v
		}
		return thisRef.base
	}
	switch {
	case p.provider():
		value := pbxapi.Versions{"": version(versions, "")}
		maps.Copy(value, versions)
		return value
	case p.sees(p.tenantID) || state == pbxapi.TenantsState || state == pbxapi.ObjectsState:
		return pbxapi.Versions{p.tenantID: version(versions, p.tenantID)}
	case state == pbxapi.UsersState && p.user.ID != "":
		return pbxapi.Versions{p.tenantID: version(thisRef.own, p.user.ID)}
	}
	return pbxapi.Versions{}
}

// seen says whether p may see change: the rule pbx.changed has always had.
func seen(p principal, change pbxapi.Change) bool {
	return p.sees(change.TenantID) || (change.Kind == "user" && change.ID == p.user.ID) ||
		(change.Kind == "object" && p.role == pbxapi.RoleUser && change.TenantID == p.tenantID) ||
		(change.Kind == "tenant" && change.ID == p.tenantID)
}

// Connected is pbxd's ClientsConfig.Connected: it gives the client its
// own value of each state it takes, which its snapshot then holds.
func (thisRef *Service) Connected(client *clienthost.Client) {
	takes := []string{}
	for state := range pbxapi.States {
		if client.Takes(state) {
			takes = append(takes, state)
		}
	}
	if len(takes) == 0 {
		return
	}
	p, err := thisRef.principalOf(context.Background(), client.Identity())
	if err != nil {
		return // anonymous: it may only sign in
	}
	thisRef.states.lock.Lock()
	defer thisRef.states.lock.Unlock()
	for _, state := range takes {
		_, _ = client.SetState(state, thisRef.states.valueLocked(p, state))
	}
}

// changedState moves change's state on and gives each client taking it
// that may see the change its new value.
func (thisRef *Service) changedState(ctx context.Context, change pbxapi.Change) {
	state := pbxapi.StateOf(change.Kind)
	if state == "" {
		return
	}
	type told struct {
		client *clienthost.Client
		p      principal
	}
	var tell []told
	if thisRef.clients != nil {
		for _, client := range thisRef.clients.Clients() {
			if !client.Takes(state) {
				continue
			}
			if p, err := thisRef.principalOf(ctx, client.Identity()); err == nil && seen(p, change) {
				tell = append(tell, told{client, p})
			}
		}
	}
	s := thisRef.states
	s.lock.Lock()
	defer s.lock.Unlock()
	versions := s.versions[state]
	if versions == nil {
		versions = map[string]uint64{}
		s.versions[state] = versions
	}
	s.bumpLocked(versions, change.TenantID)
	if change.Kind == "user" {
		s.bumpLocked(s.own, change.ID)
	}
	for _, t := range tell {
		_, _ = t.client.SetState(state, s.valueLocked(t.p, state))
	}
}
