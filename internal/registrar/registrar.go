// Package registrar is pbxd's side of SIP registration (telephony.md's
// "pbxd's" column): which tenant a request's domain names, the
// credentials of a SIP username, and where each device is registered (the
// location service). goframework.io's networking-sip parses REGISTER,
// checks digest answers through a lookup and keeps the flows; it asks
// these for the policy.
package registrar

import (
	"errors"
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
}

// Allows says whether the device may register or call from address.
func (thisRef Credential) Allows(address netip.Addr) bool {
	if len(thisRef.AllowFrom) == 0 {
		return true
	}
	address = address.Unmap()
	return slices.ContainsFunc(thisRef.AllowFrom, func(p netip.Prefix) bool { return p.Contains(address) })
}

// Directory holds the devices' credentials by tenant and username, built
// from the configuration and replaced as it changes.
type Directory struct {
	mutex sync.RWMutex
	byKey map[string]Credential // tenant ID + "\x00" + lowercased username
}

// NewDirectory is an empty directory.
func NewDirectory() *Directory { return &Directory{byKey: map[string]Credential{}} }

// Load replaces a tenant's credentials with its devices'.
func (thisRef *Directory) Load(tenantID string, objects []pbxapi.Object) {
	fresh := map[string]Credential{}
	for _, o := range objects {
		if o.Kind != pbxapi.KindDevice || o.Disabled || o.TenantID != tenantID {
			continue
		}
		d := o.Device
		credential := Credential{TenantID: tenantID, DeviceID: o.ID, ExtensionID: d.ExtensionID, Username: d.Username, Secret: d.Secret, MaxContacts: max(d.MaxContacts, 1)}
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
}

// Forget drops a tenant's credentials (a tenant deleted or disabled).
func (thisRef *Directory) Forget(tenantID string) { thisRef.Load(tenantID, nil) }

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
	Flow        string // networking-sip's flow ID: the connection to send over
	Source      netip.AddrPort
	Transport   string
	UserAgent   string
	InstanceID  string // RFC 5626's +sip.instance
	RegID       int    // and reg-id
	Registered  time.Time
	Expires     time.Time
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
		if b.InstanceID != "" && old.InstanceID == b.InstanceID && old.RegID == b.RegID {
			return true
		}
		return old.Contact == b.Contact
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
// gone, and a phone behind NAT cannot be reached otherwise.
func (thisRef *Location) FlowClosed(flow string) {
	thisRef.mutex.Lock()
	defer thisRef.mutex.Unlock()
	for device, bindings := range thisRef.byDevice {
		thisRef.store(device, slices.DeleteFunc(bindings, func(b Binding) bool { return b.Flow == flow && b.Transport != "udp" }))
	}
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

// Expire forgets the bindings past their expiry.
func (thisRef *Location) Expire() {
	thisRef.mutex.Lock()
	defer thisRef.mutex.Unlock()
	now := thisRef.now()
	for device := range thisRef.byDevice {
		thisRef.store(device, thisRef.live(device, now))
	}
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
