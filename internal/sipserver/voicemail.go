package sipserver

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"time"

	"github.com/codemodify/comms-pbx/internal/engine"
	"github.com/codemodify/comms-pbx/internal/mailbox"
	"github.com/codemodify/comms-pbx/internal/media"
	"github.com/codemodify/comms-pbx/internal/registrar"
	"github.com/codemodify/comms-pbx/pbxapi"
	email "goframework.io/codecs-text-email"
	sip "goframework.io/networking-sip"
	"goframework.io/networking-sip/dialog"
)

// MaxMessage is the longest voicemail message taken.
const MaxMessage = 3 * time.Minute

// VoicemailNumber is what an extension dials to hear its messages.
const VoicemailNumber = "*97"

// voicemail takes a message: a beep, then what the caller says until they
// hang up, press # or MaxMessage passes, into the box's folder; then the
// box's phones' message-waiting lights, and its e-mail.
type voicemail struct {
	server   *Server
	tenantID string
}

func (thisRef voicemail) Leave(ctx context.Context, box pbxapi.Object, channel engine.Channel, call engine.Call) error {
	l, ok := channel.(*leg)
	if !ok {
		return errors.New("sipserver: a leg of another kind")
	}
	server := thisRef.server
	if server.settings.Voicemail == "" {
		return errors.New("no folder for voicemail")
	}
	beep, err := media.Tone("1000", "0.5 on", time.Second)
	if err != nil {
		return err
	}
	if _, err := l.media.PlaySamples(ctx, beep, false); err != nil {
		return err
	}
	store := mailbox.Store{Folder: server.settings.Voicemail}
	at := time.Now()
	path := filepath.Join(store.Box(thisRef.tenantID, box.ID), mailbox.Name(at, call.From))
	if _, err := l.media.Record(ctx, path, MaxMessage); err != nil {
		return err
	}
	// by the clock: phones that send nothing in silence leave shorter files
	length := time.Since(at)
	if length < time.Second {
		os.Remove(path) // hung up at the beep: no message
		return nil
	}
	if server.settings.Log != nil {
		server.settings.Log.Infof("a message of %v from %s in voicemail %q", length.Round(time.Second), call.From, box.Name)
	}
	server.mail(box, call.From, at, length, path)
	server.messageWaiting(thisRef.tenantID, box.ID)
	return nil
}

// mail sends a box's owner a new message's notice, with the recording
// when the box says so (then deleted, when it says that too).
func (thisRef *Server) mail(box pbxapi.Object, from string, at time.Time, length time.Duration, path string) {
	v := box.Voicemail
	if v == nil || v.Email == "" || thisRef.settings.Mail == nil {
		return
	}
	to, err := email.ParseAddress(v.Email)
	if err != nil {
		return
	}
	minutes := fmt.Sprintf("%d:%02d", int(length.Minutes()), int(length.Seconds())%60)
	message := &email.Message{
		From:    thisRef.settings.MailFrom,
		To:      []email.Address{*to},
		Subject: fmt.Sprintf("Voicemail from %s (%s)", from, minutes),
		Date:    at,
		Text:    fmt.Sprintf("A message of %s from %s came for %s at %s.\n", minutes, from, box.Name, at.Format("Mon 2 Jan 2006 15:04 MST")),
	}
	if v.Attach {
		data, err := os.ReadFile(path)
		if err != nil {
			return
		}
		message.Attachments = []email.Part{{Name: filepath.Base(path), Type: "audio/wav", Data: data}}
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	if err := thisRef.settings.Mail(ctx, message); err != nil {
		if thisRef.settings.Log != nil {
			thisRef.settings.Log.Warningf("voicemail %q: e-mail to %s: %v", box.Name, v.Email, err)
		}
		return
	}
	if v.Attach && v.DeleteAfterEmail {
		os.Remove(path)
	}
}

// listen plays an extension's own box to it (dialled VoicemailNumber):
// each message after a beep, new ones first; 7 deletes it, 4 plays it
// again, anything else or nothing keeps it as heard.
func (thisRef *Server) listen(ctx context.Context, l *leg, credential registrar.Credential) {
	box, err := thisRef.settings.Calls.Mailbox(ctx, credential.TenantID, credential.ExtensionID)
	if err != nil {
		l.Hangup("not found")
		return
	}
	if err := l.Answer(ctx); err != nil {
		return
	}
	store := mailbox.Store{Folder: thisRef.settings.Voicemail}
	messages, _ := store.Messages(credential.TenantID, box.ID)
	beep, _ := media.Tone("1000", "0.2 on", time.Second)
	for _, m := range messages {
		for {
			if _, err := l.media.PlaySamples(ctx, beep, false); err != nil {
				return
			}
			digit, err := l.media.PlayFile(ctx, m.Path, true)
			if err != nil && ctx.Err() != nil {
				return
			}
			if digit == "" {
				digit, _ = l.media.Collect(ctx, 1, 3*time.Second)
			}
			if digit == "4" {
				continue
			}
			if digit == "7" {
				store.Delete(m)
			} else {
				store.Heard(m)
			}
			break
		}
		thisRef.messageWaiting(credential.TenantID, box.ID)
	}
	goodbye, _ := media.Tone("425", "0.15 on 0.1 off 0.15 on", time.Second)
	l.media.PlaySamples(ctx, goodbye, false)
	l.Hangup("normal")
}

// subscriptions are the phones watching boxes' message-waiting (RFC
// 3842), by tenant and box.
type subscriptions struct {
	mutex sync.Mutex
	boxes map[string][]*dialog.Notifier
}

// subscribe takes a phone's SUBSCRIBE to message-summary for its
// extension's box.
func (thisRef *Server) subscribe(transaction *sip.ServerTransaction, credential registrar.Credential) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	box, err := thisRef.settings.Calls.Mailbox(ctx, credential.TenantID, credential.ExtensionID)
	if err != nil {
		_ = transaction.Reply(404, "No voicemail")
		return
	}
	notifier, err := dialog.AcceptSubscription(ctx, transaction, dialog.NotifierSettings{
		Settings:    dialog.Settings{ByFlow: true},
		MinExpires:  60 * time.Second,
		MaxExpires:  time.Hour,
		ContentType: "application/simple-message-summary",
		Body:        thisRef.summary(credential.TenantID, box.ID),
	})
	if err != nil {
		return
	}
	key := credential.TenantID + "/" + box.ID
	s := &thisRef.mwi
	s.mutex.Lock()
	if s.boxes == nil {
		s.boxes = map[string][]*dialog.Notifier{}
	}
	s.boxes[key] = append(s.boxes[key], notifier)
	s.mutex.Unlock()
	go func() {
		<-notifier.Done()
		s.mutex.Lock()
		defer s.mutex.Unlock()
		list := s.boxes[key]
		for i, n := range list {
			if n == notifier {
				s.boxes[key] = append(list[:i:i], list[i+1:]...)
				break
			}
		}
	}()
}

// summary is a box's message-summary body.
func (thisRef *Server) summary(tenantID, boxID string) []byte {
	fresh, heard := mailbox.Store{Folder: thisRef.settings.Voicemail}.Count(tenantID, boxID)
	return (&dialog.MessageSummary{Waiting: fresh > 0, Classes: []dialog.MessageClass{{Name: "Voice-Message", New: fresh, Old: heard}}}).Marshal()
}

// MessageWaiting tells the phones watching a box how many messages it
// holds (after the UIs changed them).
func (thisRef *Server) MessageWaiting(tenantID, boxID string) {
	thisRef.messageWaiting(tenantID, boxID)
}

// messageWaiting tells the phones watching a box how many messages it
// holds.
func (thisRef *Server) messageWaiting(tenantID, boxID string) {
	s := &thisRef.mwi
	s.mutex.Lock()
	notifiers := append([]*dialog.Notifier(nil), s.boxes[tenantID+"/"+boxID]...)
	s.mutex.Unlock()
	body := thisRef.summary(tenantID, boxID)
	for _, n := range notifiers {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		_ = n.Notify(ctx, "application/simple-message-summary", body)
		cancel()
	}
}
