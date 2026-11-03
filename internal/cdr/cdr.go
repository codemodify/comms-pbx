// Package cdr records calls: a Recorder is the call engine's Observer for
// one call, and keeps the call (CDR) with its steps (CEL) when its caller
// hangs up.
package cdr

import (
	"context"
	"sync"
	"time"

	"github.com/codemodify/comms-pbx/internal/engine"
	"github.com/codemodify/comms-pbx/internal/store"
	"github.com/codemodify/comms-pbx/pbxapi"
)

// Recorder records one call.
type Recorder struct {
	mutex  sync.Mutex
	store  *store.Store
	record pbxapi.CallRecord
	now    func() time.Time
	// Failed is told when the record cannot be kept.
	Failed func(error)
}

// New starts recording call, inbound or internal.
func New(s *store.Store, call engine.Call, direction string) *Recorder {
	r := &Recorder{store: s, now: time.Now}
	r.record = pbxapi.CallRecord{ID: store.NewID(), TenantID: call.TenantID, Direction: direction, From: call.From, To: call.To, Started: r.now().UTC()}
	if call.Extension != nil {
		r.record.ExtensionID = call.Extension.ID
	}
	return r
}

// ID is the call's record's ID.
func (thisRef *Recorder) ID() string { return thisRef.record.ID }

func (thisRef *Recorder) Step(o pbxapi.Object, kind, detail string) {
	thisRef.mutex.Lock()
	defer thisRef.mutex.Unlock()
	thisRef.record.Events = append(thisRef.record.Events, pbxapi.CallEvent{At: thisRef.now().UTC(), Kind: kind, ObjectID: o.ID, Name: o.Name, Detail: detail})
}

func (thisRef *Recorder) End(how, detail string) {
	thisRef.mutex.Lock()
	defer thisRef.mutex.Unlock()
	thisRef.record.End, thisRef.record.Detail = how, detail
	thisRef.record.Events = append(thisRef.record.Events, pbxapi.CallEvent{At: thisRef.now().UTC(), Kind: "end", Detail: detail})
}

func (thisRef *Recorder) Answered(by *pbxapi.Object) {
	thisRef.mutex.Lock()
	defer thisRef.mutex.Unlock()
	thisRef.record.Answered = thisRef.now().UTC()
	if by != nil {
		thisRef.record.AnsweredBy = by.ID
	}
}

// Hangup keeps the record.
func (thisRef *Recorder) Hangup() {
	thisRef.mutex.Lock()
	thisRef.record.Ended = thisRef.now().UTC()
	record := thisRef.record
	thisRef.mutex.Unlock()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := thisRef.store.AddCall(ctx, record); err != nil && thisRef.Failed != nil {
		thisRef.Failed(err)
	}
}
