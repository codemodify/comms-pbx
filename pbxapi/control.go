package pbxapi

import "context"

//go:generate go run goframework.io/app-plugin/stub Control

// Control is call control (design D4): how a program node's program
// drives the calls handed to it, in place of Asterisk's AGI and ARI. A
// program connects as any client does (on pbxd's Unix socket, or signed
// in as one of the tenant's admins), calls Serve, and is offered each
// call reaching a program node that names it (OfferedEvent); it answers,
// plays, collects digits, then returns the call to the graph (Return),
// sends it on (Transfer) or hangs up. A call it does not return within
// the node's timeout, or that it is driving when it disconnects, takes
// the node's OnError.
type Control interface {
	// Serve takes the calls of the tenant's program nodes naming Program,
	// until this client disconnects: admins of the tenant and providers.
	// Several clients may serve one program: each call goes to one.
	Serve(ctx context.Context, in ServeInput) error
	// Answer answers a call offered.
	Answer(ctx context.Context, callID string) error
	// Play plays one of the tenant's prompts; interruptible, the first
	// digit pressed stops it and is returned.
	Play(ctx context.Context, in PlayInput) (string, error)
	// Collect gathers up to Max digits, until TimeoutSeconds pass without
	// one or "#" ends them.
	Collect(ctx context.Context, in CollectInput) (string, error)
	// Transfer sends the call to a number (an extension's, a ring group's,
	// an outside one), out of the program's hands.
	Transfer(ctx context.Context, in TransferInput) error
	// Return gives the call back to the graph: to the node's result named
	// Result, else its OnReturn.
	Return(ctx context.Context, in ReturnInput) error
	// Hangup ends the call.
	Hangup(ctx context.Context, callID string) error
}

// ServeInput names the program a client runs for a tenant.
type ServeInput struct {
	TenantID string `json:"tenantId"`
	Program  string `json:"program"`
}

// PlayInput is a prompt to play to a call.
type PlayInput struct {
	CallID        string `json:"callId"`
	PromptID      string `json:"promptId"`
	Interruptible bool   `json:"interruptible,omitempty"`
}

// CollectInput is digits to gather from a call.
type CollectInput struct {
	CallID         string `json:"callId"`
	Max            int    `json:"max"`
	TimeoutSeconds int    `json:"timeoutSeconds,omitempty"`
}

// TransferInput sends a call to a number.
type TransferInput struct {
	CallID string `json:"callId"`
	Number string `json:"number"`
}

// ReturnInput gives a call back to the graph with a result.
type ReturnInput struct {
	CallID string `json:"callId"`
	Result string `json:"result,omitempty"`
}

// CallOffer is a call handed to a program (OfferedEvent): its node's
// Params are the program's settings.
type CallOffer struct {
	CallID   string            `json:"callId"`
	TenantID string            `json:"tenantId"`
	Program  string            `json:"program"`
	NodeID   string            `json:"nodeId"`
	From     string            `json:"from"`
	To       string            `json:"to"`
	Params   map[string]string `json:"params,omitempty"`
}

// CallEnded tells a program a call it had is out of its hands (EndedEvent):
// the caller hung up, or the node's timeout passed.
type CallEnded struct {
	CallID string `json:"callId"`
	Why    string `json:"why"`
}

// The call-control events.
const (
	OfferedEvent = "pbx.call.offered"
	EndedEvent   = "pbx.call.ended"
)
