package mailbox

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	spec "goframework.io/codecs-audio-spec"
	wav "goframework.io/codecs-container-wav"
)

func TestMessages(t *testing.T) {
	store := Store{Folder: t.TempDir()}
	box := store.Box("acme", "vm-201")
	if err := os.MkdirAll(box, 0o700); err != nil {
		t.Fatal(err)
	}
	at := time.Date(2026, 11, 9, 19, 36, 4, 555e6, time.UTC)
	for i, from := range []string{"+12125550100", "201", ""} {
		os.WriteFile(filepath.Join(box, Name(at.Add(time.Duration(2-i)*time.Minute), from)), []byte("RIFF"), 0o600)
	}
	messages, err := store.Messages("acme", "vm-201")
	if err != nil || len(messages) != 3 || messages[0].From != "unknown" || messages[2].From != "+12125550100" || !messages[0].At.Equal(at) {
		t.Fatalf("messages %+v, %v", messages, err)
	}
	if err := store.Heard(messages[0]); err != nil {
		t.Fatal(err)
	}
	if err := store.Delete(messages[1]); err != nil {
		t.Fatal(err)
	}
	if fresh, heard := store.Count("acme", "vm-201"); fresh != 1 || heard != 1 {
		t.Fatalf("new %d, heard %d", fresh, heard)
	}
	if messages, _ := store.Messages("acme", "vm-201"); !messages[0].New || messages[1].New || messages[1].From != "unknown" {
		t.Fatalf("after: %+v", messages)
	}
	if got := store.Box("..", "a/b"); filepath.Dir(filepath.Dir(got)) != store.Folder {
		t.Fatalf("a box out of the store: %s", got)
	}
	if fresh, heard := store.Count("acme", "nobody"); fresh+heard != 0 {
		t.Fatal("a box with no folder has messages")
	}
}

func TestSecondsFromTheHeader(t *testing.T) {
	store := Store{Folder: t.TempDir()}
	box := store.Box("acme", "vm")
	os.MkdirAll(box, 0o700)
	file, err := os.Create(filepath.Join(box, Name(time.Now(), "201")))
	if err != nil {
		t.Fatal(err)
	}
	writer, err := wav.Create(file, wav.Settings{Format: spec.Format{Rate: 16000, Channels: 1, Sample: spec.S16}})
	if err != nil {
		t.Fatal(err)
	}
	writer.WriteFrame(&spec.Frame{Format: spec.Format{Rate: 16000, Channels: 1, Sample: spec.S16}, Samples: 32000, S16: make([]int16, 32000)})
	writer.Close()
	file.Close()
	if messages, _ := store.Messages("acme", "vm"); len(messages) != 1 || messages[0].Seconds() != 2 {
		t.Fatalf("2 s at 16 kHz: %+v", messages)
	}
}
