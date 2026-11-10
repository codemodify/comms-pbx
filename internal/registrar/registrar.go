// Package registrar is pbxd's side of SIP registration (telephony.md's
// "pbxd's" column): which tenant a request's domain names, the
// credentials of a SIP username, and where each device is registered (the
// location service). goframework.io's networking-sip parses REGISTER,
// checks digest answers through a lookup and keeps the flows; it asks
// these for the policy.
package registrar

import (
	"errors"
	"maps"
	"net/netip"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/codemodify/comms-pbx/pbxapi"
)

// Errors of registration.
var (
	ErrUnknownDomain = errors.New("no tenant has this SIP domain")
	ErrUnknownUser   = errors.New("no device has this SIP username")
	ErrNotAllowed    = errors.New("the device may not register from this address")
)

// Domains says which tenant a SIP domain belongs to: "<slug>.<Base>"
// ("acme.pbx.example.com"), or Default's for any other domain (a
// one-company install, whose phones register to its address).
type Domains struct {
	Base    string // "pbx.example.com"
	Default string // a tenant's slug; "" for none
}

// Tenant is the slug of the tenant domain belongs to.
func (thisRef Domains) Tenant(domain string) (string, error) {
	domain = strings.ToLower(strings.TrimSuffix(domain, "."))
	if host, _, err := splitPort(domain); err == nil {
		domain = host
	}
	if thisRef.Base != "" {
		if slug, ok := strings.CutSuffix(domain, "."+strings.ToLower(thisRef.Base)); ok && slug != "" && !strings.Contains(slug, ".") {
			return slug, nil
		}
	}
	if thisRef.Default != "" {
		return thisRef.Default, nil
	}
	return "", ErrUnknownDomain
}

func splitPort(hostport string) (string, string, error) {
	if address, err := netip.ParseAddrPort(hostport); err == nil {
		return address.Addr().String(), "", nil
	}
	if i := strings.LastIndexByte(hostport, ':'); i > 0 && !strings.Contains(hostport[:i], ":") {
		return hostport[:i], hostport[i+1:], nil
	}
	return hostport, "", errors.New("no port")
}

// Credential is what digest authentication and registration need of a
// device.
type Credential struct {
	TenantID    string
	DeviceID    string
	ExtensionID string
	Username    string
	Secret      string
	AllowFrom   []netip.Prefix
	MaxContacts int
	// Digest is the device's digest algorithms (pbxapi.Device.Digest).
	Digest string
}

// Allows says whether the device may register or call from address.
func (thisRef Credential) Allows(address netip.Addr) bool {
	if len(thisRef.AllowFrom) == 0 {
		return true
	}
	address = address.Unmap()
	return slices.ContainsFunc(thisRef.AllowFrom, func(p netip.Prefix) bool { return p.Contains(address) })
}

// Directory holds the devices' credentials by tenant and username and the
// tenants' trunks, built from the configuration and replaced as it
// changes, and the tenants by slug (their SIP domains name them so).
type Directory struct {
	mutex   sync.RWMutex
	byKey   map[string]Credential    // tenant ID + "\x00" + lowercased username
	bySlug  map[string]string        // slug: tenant ID
	trunks  map[string]pbxapi.Object // ID: an enabled trunk
	changed chan struct{}
}

// NewDirectory is an empty directory.
func NewDirectory() *Directory {
	return &Directory{byKey: map[string]Credential{}, bySlug: map[string]string{}, trunks: map[string]pbxapi.Object{}, changed: make(chan struct{}, 1)}
}

// Changed tells each Load (the trunks to register may have changed).
func (thisRef *Directory) Changed() <-chan struct{} { return thisRef.changed }

// Trunks are every tenant's enabled trunks.
func (thisRef *Directory) Trunks() []pbxapi.Object {
	thisRef.mutex.RLock()
	defer thisRef.mutex.RUnlock()
	out := make([]pbxapi.Object, 0, len(thisRef.trunks))
	for _, t := range thisRef.trunks {
		out = append(out, t)
	}
	slices.SortFunc(out, func(a, b pbxapi.Object) int { return strings.Compare(a.ID, b.ID) })
	return out
}

// Slug is a tenant's slug, "" for one not loaded.
func (thisRef *Directory) Slug(tenantID string) string {
	thisRef.mutex.RLock()
	defer thisRef.mutex.RUnlock()
	for slug, id := range thisRef.bySlug {
		if id == tenantID {
			return slug
		}
	}
	return ""
}

// Load replaces a tenant's credentials with its devices', and its trunks
// with those among objects.
func (thisRef *Directory) Load(tenantID, slug string, objects []pbxapi.Object) {
	defer func() {
		select {
		case thisRef.changed <- struct{}{}:
		default:
		}
	}()
	fresh := map[string]Credential{}
	trunks := map[string]pbxapi.Object{}
	for _, o := range objects {
		if o.Kind == pbxapi.KindTrunk && !o.Disabled && o.TenantID == tenantID && o.Trunk != nil {
			trunks[o.ID] = o
		}
		if o.Kind != pbxapi.KindDevice || o.Disabled || o.TenantID != tenantID {
			continue
		}
		d := o.Device
		credential := Credential{TenantID: tenantID, DeviceID: o.ID, ExtensionID: d.ExtensionID, Username: d.Username, Secret: d.Secret, MaxContacts: max(d.MaxContacts, 1), Digest: d.Digest}
		for _, network := range d.AllowFrom {
			if prefix, err := netip.ParsePrefix(network); err == nil {
				credential.AllowFrom = append(credential.AllowFrom, prefix)
			}
		}
		fresh[key(tenantID, d.Username)] = credential
	}
	thisRef.mutex.Lock()
	defer thisRef.mutex.Unlock()
	for k, c := range thisRef.byKey {
		if c.TenantID == tenantID {
			delete(thisRef.byKey, k)
		}
	}
	for k, c := range fresh {
		thisRef.byKey[k] = c
	}
	for s, id := range thisRef.bySlug {
		if id == tenantID {
			delete(thisRef.bySlug, s)
		}
	}
	for id, t := range thisRef.trunks {
		if t.TenantID == tenantID {
			delete(thisRef.trunks, id)
		}
	}
	maps.Copy(thisRef.trunks, trunks)
	if slug != "" {
		thisRef.bySlug[strings.ToLower(slug)] = tenantID
	}
}

// Forget drops a tenant's credentials (a tenant deleted or disabled).
func (thisRef *Directory) Forget(tenantID string) { thisRef.Load(tenantID, "", nil) }

// Tenant is the ID of the tenant with slug, while it is loaded.
func (thisRef *Directory) Tenant(slug string) (string, bool) {
	thisRef.mutex.RLock()
	defer thisRef.mutex.RUnlock()
	id, ok := thisRef.bySlug[strings.ToLower(slug)]
	return id, ok
}

// Lookup is the credential of username in tenantID.
func (thisRef *Directory) Lookup(tenantID, username string) (Credential, error) {
	thisRef.mutex.RLock()
	defer thisRef.mutex.RUnlock()
	credential, ok := thisRef.byKey[key(tenantID, username)]
	if !ok {
		return Credential{}, ErrUnknownUser
	}
	return credential, nil
}

func key(tenantID, username string) string { return tenantID + "\x00" + strings.ToLower(username) }

// Binding is where a device is registered: a contact, reached over a flow.
type Binding struct {
	TenantID    string
	DeviceID    string
	ExtensionID string
	Contact     string // the Contact URI
	Q           int    // the q-value in thousandths; -1 for none
	Flow        string // networking-sip's flow ID: the connection to send over
	Source      netip.AddrPort
	Transport   string
	UserAgent   string
	InstanceID  string // RFC 5626's +sip.instance
	RegID       int    // and reg-id
	Registered  time.Time
	Expires     time.Time
	// Qualified is when an OPTIONS last asked the contact whether it is
	// there (zero: not yet); Reachable what it found, RoundTrip how long
	// the answer took.
	Qualified time.Time
	Reachable bool
	RoundTrip time.Duration
}

// Location is where every device is registered, in memory: registrations
// last minutes, and phones register again after a restart.
type Location struct {
	mutex    sync.Mutex
	byDevice map[string][]Binding
	now      func() time.Time
}

// NewLocation is an empty location service.
func NewLocation() *Location {
	return &Location{byDevice: map[string][]Binding{}, now: time.Now}
}

// Register adds or refreshes b for its device: a binding with the same
// instance and reg-id (RFC 5626), or else the same contact, is replaced;
// past max contacts, the oldest go. An expiry not after now removes the
// binding instead. It returns the device's bindings.
func (thisRef *Location) Register(b Binding, max int) []Binding {
	thisRef.mutex.Lock()
	defer thisRef.mutex.Unlock()
	now := thisRef.now()
	kept := thisRef.live(b.DeviceID, now)
	kept = slices.DeleteFunc(kept, func(old Binding) bool {
		same := old.Contact == b.Contact
		if b.InstanceID != "" && old.InstanceID == b.InstanceID && old.RegID == b.RegID {
			same = true
		}
		if same && old.Contact == b.Contact && old.Flow == b.Flow && b.Qualified.IsZero() {
			// a refresh keeps what qualifying found
			b.Qualified, b.Reachable, b.RoundTrip = old.Qualified, old.Reachable, old.RoundTrip
		}
		return same
	})
	if b.Expires.After(now) {
		if b.Registered.IsZero() {
			b.Registered = now
		}
		kept = append(kept, b)
	}
	slices.SortStableFunc(kept, func(a, b Binding) int { return a.Registered.Compare(b.Registered) })
	if max > 0 && len(kept) > max {
		kept = kept[len(kept)-max:]
	}
	thisRef.store(b.DeviceID, kept)
	return slices.Clone(kept)
}

// Qualified records what an OPTIONS to a device's contact found, and says
// whether the contact's reachability changed.
func (thisRef *Location) Qualified(deviceID, contact string, reachable bool, roundTrip time.Duration) bool {
	thisRef.mutex.Lock()
	defer thisRef.mutex.Unlock()
	bindings := thisRef.byDevice[deviceID]
	for i := range bindings {
		if bindings[i].Contact == contact {
			b := &bindings[i]
			changed := b.Qualified.IsZero() || b.Reachable != reachable
			b.Qualified, b.Reachable, b.RoundTrip = thisRef.now(), reachable, roundTrip
			return changed
		}
	}
	return false
}

// All are every live binding, for qualifying them.
func (thisRef *Location) All() []Binding {
	thisRef.mutex.Lock()
	defer thisRef.mutex.Unlock()
	now := thisRef.now()
	var out []Binding
	for device := range thisRef.byDevice {
		out = append(out, thisRef.live(device, now)...)
	}
	return out
}

// Unregister removes every binding of a device (REGISTER with "*").
func (thisRef *Location) Unregister(deviceID string) {
	thisRef.mutex.Lock()
	defer thisRef.mutex.Unlock()
	delete(thisRef.byDevice, deviceID)
}

// UnregisterTenant removes every binding of a tenant's devices (a tenant
// disabled or deleted).
func (thisRef *Location) UnregisterTenant(tenantID string) {
	thisRef.mutex.Lock()
	defer thisRef.mutex.Unlock()
	for device, bindings := range thisRef.byDevice {
		thisRef.store(device, slices.DeleteFunc(bindings, func(b Binding) bool { return b.TenantID == tenantID }))
	}
}

// FlowClosed removes the bindings reached over flow: their connection is
// gone, and a phone behind NAT cannot be reached otherwise. It returns the
// tenants whose bindings it removed.
func (thisRef *Location) FlowClosed(flow string) []string {
	thisRef.mutex.Lock()
	defer thisRef.mutex.Unlock()
	var tenants []string
	for device, bindings := range thisRef.byDevice {
		thisRef.store(device, slices.DeleteFunc(bindings, func(b Binding) bool {
			gone := b.Flow == flow && b.Transport != "udp"
			if gone && !slices.Contains(tenants, b.TenantID) {
				tenants = append(tenants, b.TenantID)
			}
			return gone
		}))
	}
	return tenants
}

// Device are a device's live bindings.
func (thisRef *Location) Device(deviceID string) []Binding {
	thisRef.mutex.Lock()
	defer thisRef.mutex.Unlock()
	return slices.Clone(thisRef.live(deviceID, thisRef.now()))
}

// Extension are the live bindings of an extension's devices: what ringing
// it rings.
func (thisRef *Location) Extension(extensionID string) []Binding {
	thisRef.mutex.Lock()
	defer thisRef.mutex.Unlock()
	now := thisRef.now()
	var out []Binding
	for device := range thisRef.byDevice {
		for _, b := range thisRef.live(device, now) {
			if b.ExtensionID == extensionID {
				out = append(out, b)
			}
		}
	}
	slices.SortFunc(out, func(a, b Binding) int { return a.Registered.Compare(b.Registered) })
	return out
}

// Tenant are a tenant's live bindings, for the UIs.
func (thisRef *Location) Tenant(tenantID string) []Binding {
	thisRef.mutex.Lock()
	defer thisRef.mutex.Unlock()
	now := thisRef.now()
	var out []Binding
	for device := range thisRef.byDevice {
		for _, b := range thisRef.live(device, now) {
			if b.TenantID == tenantID {
				out = append(out, b)
			}
		}
	}
	slices.SortFunc(out, func(a, b Binding) int {
		return strings.Compare(a.DeviceID+a.Contact, b.DeviceID+b.Contact)
	})
	return out
}

// Expire forgets the bindings past their expiry, and returns the tenants
// whose bindings it forgot.
func (thisRef *Location) Expire() []string {
	thisRef.mutex.Lock()
	defer thisRef.mutex.Unlock()
	now := thisRef.now()
	var tenants []string
	for device, bindings := range thisRef.byDevice {
		live := thisRef.live(device, now)
		if len(live) < len(bindings) && !slices.Contains(tenants, bindings[0].TenantID) {
			tenants = append(tenants, bindings[0].TenantID)
		}
		thisRef.store(device, live)
	}
	return tenants
}

func (thisRef *Location) live(deviceID string, now time.Time) []Binding {
	return slices.DeleteFunc(slices.Clone(thisRef.byDevice[deviceID]), func(b Binding) bool { return !b.Expires.After(now) })
}

func (thisRef *Location) store(deviceID string, bindings []Binding) {
	if len(bindings) == 0 {
		delete(thisRef.byDevice, deviceID)
		return
	}
	thisRef.byDevice[deviceID] = bindings
}
