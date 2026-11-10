package pbxapi

import (
	"context"
	"time"
)

//go:generate go run goframework.io/app-plugin/stub Live

// Live is what is happening now: where devices are registered, which
// sources are banned. Calls and queues join it with the call engine's legs.
type Live interface {
	// Registrations are a tenant's registered devices: admins and
	// operators see the tenant's, users their own.
	Registrations(ctx context.Context, tenantID string) ([]Registration, error)
	// Bans are the sources banned for failing to authenticate (providers).
	Bans(ctx context.Context) ([]Ban, error)
	// Unban lifts a ban (providers).
	Unban(ctx context.Context, address string) error
	// Trunks are a tenant's trunks as pbxd reaches them (admins and
	// operators): a registering trunk's registration, an IP trunk's
	// addresses.
	Trunks(ctx context.Context, tenantID string) ([]TrunkStatus, error)
}

// TrunkStatus is a trunk's state.
type TrunkStatus struct {
	TrunkID string `json:"trunkId"`
	// State is TrunkRegistered, TrunkRegistering, TrunkFailed (a
	// registering trunk's), or TrunkReady (an IP trunk's).
	State string `json:"state"`
	// Detail says more: the provider's last answer, why it failed.
	Detail string `json:"detail,omitempty"`
	// Expires is when a registration lapses unless refreshed.
	Expires time.Time `json:"expires,omitempty"`
	// Addresses are where its calls are taken from.
	Addresses []string `json:"addresses,omitempty"`
}

// Trunk states.
const (
	TrunkRegistered  = "registered"
	TrunkRegistering = "registering"
	TrunkFailed      = "failed"
	TrunkReady       = "ready"
)

// Registration is a device registered at a contact.
type Registration struct {
	DeviceID    string    `json:"deviceId"`
	ExtensionID string    `json:"extensionId"`
	Contact     string    `json:"contact"`
	Source      string    `json:"source"`
	Transport   string    `json:"transport"`
	UserAgent   string    `json:"userAgent,omitempty"`
	Registered  time.Time `json:"registered"`
	Expires     time.Time `json:"expires"`
	// Status is what pbxd's last OPTIONS to the contact found:
	// StatusReachable, StatusUnreachable, or "" before the first.
	Status string `json:"status,omitempty"`
	// RoundTripMs is how long its answer took, in milliseconds.
	RoundTripMs float64 `json:"roundTripMs,omitempty"`
}

// Registration statuses.
const (
	StatusReachable   = "reachable"
	StatusUnreachable = "unreachable"
)

// Ban is a source banned until a time.
type Ban struct {
	Address string    `json:"address"`
	Until   time.Time `json:"until"`
	Reason  string    `json:"reason"`
	Count   int       `json:"count"`
}
