package mailbox

import (
	"os"
	"path/filepath"
	"testing"
	"time"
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
