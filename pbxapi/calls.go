package pbxapi

import (
	"context"
	"time"
)

//go:generate go run goframework.io/app-plugin/stub Calls

// Calls are the call detail records (CDR), each with its steps (CEL):
// staff see their tenant's, users the calls they placed or answered.
type Calls interface {
	List(ctx context.Context, in CallQuery) ([]CallRecord, error)
	Get(ctx context.Context, id string) (CallRecord, error)
}

// CallQuery picks calls, newest first: a tenant's (the caller's own by
// default), one extension's when given, at most Limit (100, at most 1000),
// started before Before when given.
type CallQuery struct {
	TenantID    string    `json:"tenantId,omitempty"`
	ExtensionID string    `json:"extensionId,omitempty"`
	Limit       int       `json:"limit,omitempty"`
	Before      time.Time `json:"before,omitzero"`
}

// CallRecord is one call. Direction is "inbound" (to a DID) or "internal"
// (dialled by an extension, inside or out). End is how it ended (as a
// trace's: answered, voicemail, hangup, external, program, loop, error).
type CallRecord struct {
	ID          string      `json:"id"`
	TenantID    string      `json:"tenantId"`
	Direction   string      `json:"direction"`
	From        string      `json:"from"`
	To          string      `json:"to"`
	ExtensionID string      `json:"extensionId,omitempty"`
	AnsweredBy  string      `json:"answeredBy,omitempty"`
	Started     time.Time   `json:"started"`
	Answered    time.Time   `json:"answered,omitzero"`
	Ended       time.Time   `json:"ended,omitzero"`
	End         string      `json:"end"`
	Detail      string      `json:"detail,omitempty"`
	Events      []CallEvent `json:"events,omitempty"`
}

// CallEvent is a step of a call.
type CallEvent struct {
	At       time.Time `json:"at"`
	Kind     string    `json:"kind"`
	ObjectID string    `json:"objectId,omitempty"`
	Name     string    `json:"name,omitempty"`
	Detail   string    `json:"detail"`
}
