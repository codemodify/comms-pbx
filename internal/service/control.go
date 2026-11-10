package service

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/codemodify/comms-pbx/internal/engine"
	"github.com/codemodify/comms-pbx/internal/store"
	"github.com/codemodify/comms-pbx/pbxapi"
	"goframework.io/app-spec/kit/clienthost"
)

// Control implements pbxapi.Control.
func (thisRef *Service) Control() pbxapi.Control { return controlAPI{thisRef} }

type controlAPI struct{ *Service }

// programs are the clients serving programs, and the calls offered them.
type programs struct {
	mutex   sync.Mutex
	serving map[string][]*clienthost.Client // tenant ID + "/" + program
	next    map[string]int                  // whose turn it is
	calls   map[string]*controlled          // by call ID
}

// controlled is a call in a program's hands.
type controlled struct {
	id       string
	tenantID string
	client   *clienthost.Client
	leg      engine.Channel
	ctx      context.Context
	done     chan outcome
	once     sync.Once
}

type outcome struct {
	result string
	err    error
}

func (thisRef *controlled) finish(o outcome) bool {
	finished := false
	thisRef.once.Do(func() {
		thisRef.done <- o
		finished = true
	})
	return finished
}

func (thisRef controlAPI) Serve(ctx context.Context, in pbxapi.ServeInput) error {
	p, err := thisRef.caller(ctx)
	if err != nil {
		return err
	}
	if in.TenantID == "" {
		in.TenantID = p.tenantID
	}
	if !p.manages(in.TenantID) {
		return pbxapi.ErrForbidden
	}
	in.Program = strings.TrimSpace(in.Program)
	if in.Program == "" {
		return invalid("a program to serve")
	}
	client := clienthost.ClientOf(ctx)
	if client == nil {
		return errors.New("no client")
	}
	key := in.TenantID + "/" + in.Program
	programs := &thisRef.programs
	programs.mutex.Lock()
	if programs.serving == nil {
		programs.serving, programs.next, programs.calls = map[string][]*clienthost.Client{}, map[string]int{}, map[string]*controlled{}
	}
	for _, c := range programs.serving[key] {
		if c == client {
			programs.mutex.Unlock()
			return nil
		}
	}
	programs.serving[key] = append(programs.serving[key], client)
	programs.mutex.Unlock()
	go func() {
		<-client.Done()
		programs.mutex.Lock()
		defer programs.mutex.Unlock()
		list := programs.serving[key]
		for i, c := range list {
			if c == client {
				programs.serving[key] = append(list[:i:i], list[i+1:]...)
				break
			}
		}
	}()
	return thisRef.record(ctx, p, in.TenantID, "program.serve", "program/"+in.Program, client.Name())
}

// programRunner is the engine's Programs for real calls: each call to a
// program node offered to one of the clients serving its program, in
// turn, and waited for.
type programRunner struct{ *Service }

func (thisRef programRunner) Run(ctx context.Context, node pbxapi.Object, leg engine.Channel, call engine.Call) (string, error) {
	if node.Program == nil {
		return "", errors.New("not a program node")
	}
	programs := &thisRef.programs
	key := call.TenantID + "/" + node.Program.Program
	programs.mutex.Lock()
	var client *clienthost.Client
	if list := programs.serving[key]; len(list) > 0 {
		i := programs.next[key] % len(list)
		programs.next[key] = i + 1
		client = list[i]
	}
	if client == nil {
		programs.mutex.Unlock()
		return "", fmt.Errorf("no program %q is connected", node.Program.Program)
	}
	c := &controlled{id: store.NewID(), tenantID: call.TenantID, client: client, leg: leg, ctx: ctx, done: make(chan outcome, 1)}
	programs.calls[c.id] = c
	programs.mutex.Unlock()
	defer func() {
		programs.mutex.Lock()
		delete(programs.calls, c.id)
		programs.mutex.Unlock()
	}()
	if err := client.Publish(pbxapi.OfferedEvent, pbxapi.CallOffer{CallID: c.id, TenantID: call.TenantID, Program: node.Program.Program,
		NodeID: node.ID, From: call.From, To: call.To, Params: node.Program.Params}); err != nil {
		return "", fmt.Errorf("program %q: %w", node.Program.Program, err)
	}
	select {
	case o := <-c.done:
		return o.result, o.err
	case <-client.Done():
		c.finish(outcome{})
		return "", fmt.Errorf("program %q disconnected", node.Program.Program)
	case <-ctx.Done():
		c.finish(outcome{})
		why := "the caller hung up"
		if errors.Is(ctx.Err(), context.DeadlineExceeded) {
			why = "the program node's timeout passed"
		}
		_ = client.Publish(pbxapi.EndedEvent, pbxapi.CallEnded{CallID: c.id, Why: why})
		return "", ctx.Err()
	}
}

// call is a call offered to the client calling: no other may drive it.
func (thisRef controlAPI) call(ctx context.Context, id string) (*controlled, error) {
	if _, err := thisRef.caller(ctx); err != nil {
		return nil, err
	}
	programs := &thisRef.programs
	programs.mutex.Lock()
	c, ok := programs.calls[id]
	programs.mutex.Unlock()
	if !ok || c.client != clienthost.ClientOf(ctx) {
		return nil, pbxapi.ErrNotFound
	}
	return c, nil
}

func (thisRef controlAPI) Answer(ctx context.Context, callID string) error {
	c, err := thisRef.call(ctx, callID)
	if err != nil {
		return err
	}
	return c.leg.Answer(c.ctx)
}

func (thisRef controlAPI) Play(ctx context.Context, in pbxapi.PlayInput) (string, error) {
	c, err := thisRef.call(ctx, in.CallID)
	if err != nil {
		return "", err
	}
	prompt, err := thisRef.store.Object(ctx, in.PromptID)
	if err != nil || prompt.TenantID != c.tenantID || prompt.Kind != pbxapi.KindPrompt {
		return "", fmt.Errorf("%w: prompt %s", pbxapi.ErrNotFound, in.PromptID)
	}
	return c.leg.Play(both(ctx, c.ctx), prompt, in.Interruptible)
}

func (thisRef controlAPI) Collect(ctx context.Context, in pbxapi.CollectInput) (string, error) {
	c, err := thisRef.call(ctx, in.CallID)
	if err != nil {
		return "", err
	}
	if in.Max < 1 || in.Max > 64 {
		return "", invalid("collect 1 to 64 digits")
	}
	timeout := time.Duration(min(max(in.TimeoutSeconds, 1), 300)) * time.Second
	if in.TimeoutSeconds == 0 {
		timeout = 5 * time.Second
	}
	return c.leg.Collect(both(ctx, c.ctx), in.Max, timeout)
}

func (thisRef controlAPI) Transfer(ctx context.Context, in pbxapi.TransferInput) error {
	c, err := thisRef.call(ctx, in.CallID)
	if err != nil {
		return err
	}
	if strings.TrimSpace(in.Number) == "" {
		return invalid("a number to transfer to")
	}
	if !c.finish(outcome{err: engine.Transfer{Number: strings.TrimSpace(in.Number)}}) {
		return pbxapi.ErrNotFound
	}
	return nil
}

func (thisRef controlAPI) Return(ctx context.Context, in pbxapi.ReturnInput) error {
	c, err := thisRef.call(ctx, in.CallID)
	if err != nil {
		return err
	}
	if !c.finish(outcome{result: in.Result}) {
		return pbxapi.ErrNotFound
	}
	return nil
}

func (thisRef controlAPI) Hangup(ctx context.Context, callID string) error {
	c, err := thisRef.call(ctx, callID)
	if err != nil {
		return err
	}
	c.leg.Hangup("normal")
	c.finish(outcome{err: engine.ErrUnknown})
	return nil
}

// both is a context that ends when either does: a program's request, and
// the call it acts on.
func both(a, b context.Context) context.Context {
	ctx, cancel := context.WithCancel(a)
	context.AfterFunc(b, cancel)
	return ctx
}
