// Package mailbox keeps voicemail messages (design D12's milestone 5): a
// box's messages are WAV files in its folder, <tenant>/<box>/, named by
// when they came and from whom ("20261109T193604.555Z-+12125550100.wav");
// those heard move to its old/ folder.
package mailbox

import (
	"encoding/binary"
	"errors"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"
)

// Store is the boxes' folder.
type Store struct{ Folder string }

// Message is a message in a box.
type Message struct {
	ID   string // its file's name
	Path string
	From string
	At   time.Time
	New  bool
	Size int64
	rate int64 // bytes a second, from its WAV header
}

const stamp = "20060102T150405.000Z"

// Box is a box's folder.
func (thisRef Store) Box(tenantID, boxID string) string {
	return filepath.Join(thisRef.Folder, safe(tenantID), safe(boxID))
}

// safe is an ID as one folder's name: never a path out of the store.
func safe(id string) string {
	if id == "" || id == "." || id == ".." {
		return "_"
	}
	return strings.NewReplacer("/", "_", "\\", "_", "\x00", "_").Replace(id)
}

// Name is a new message's file name.
func Name(at time.Time, from string) string {
	from = strings.Map(func(r rune) rune {
		if r >= '0' && r <= '9' || r == '+' {
			return r
		}
		return -1
	}, from)
	if from == "" {
		from = "unknown"
	}
	return at.UTC().Format(stamp) + "-" + from + ".wav"
}

// Messages are a box's messages: the new, then those heard, each oldest
// first.
func (thisRef Store) Messages(tenantID, boxID string) ([]Message, error) {
	folder := thisRef.Box(tenantID, boxID)
	fresh, err := read(folder, true)
	if err != nil {
		return nil, err
	}
	heard, err := read(filepath.Join(folder, "old"), false)
	if err != nil {
		return nil, err
	}
	return append(fresh, heard...), nil
}

func read(folder string, fresh bool) ([]Message, error) {
	entries, err := os.ReadDir(folder)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var messages []Message
	for _, entry := range entries {
		name := entry.Name()
		if entry.IsDir() || !strings.HasSuffix(name, ".wav") {
			continue
		}
		m := Message{ID: name, Path: filepath.Join(folder, name), New: fresh}
		if info, err := entry.Info(); err == nil {
			m.Size = info.Size()
		}
		m.rate = byteRate(m.Path)
		when, from, _ := strings.Cut(strings.TrimSuffix(name, ".wav"), "-")
		m.At, _ = time.Parse(stamp, when)
		m.From = from
		messages = append(messages, m)
	}
	slices.SortFunc(messages, func(a, b Message) int { return a.At.Compare(b.At) })
	return messages, nil
}

// ErrNotFound is a message a box does not have.
var ErrNotFound = errors.New("mailbox: no such message")

// Find is a box's message by its ID.
func (thisRef Store) Find(tenantID, boxID, id string) (Message, error) {
	messages, err := thisRef.Messages(tenantID, boxID)
	if err != nil {
		return Message{}, err
	}
	for _, m := range messages {
		if m.ID == id {
			return m, nil
		}
	}
	return Message{}, ErrNotFound
}

// Seconds is about how long a message plays: its size over its WAV
// header's byte rate (16-bit PCM at 8 kHz, as pbxd records, when the header
// does not read).
func (thisRef Message) Seconds() int {
	rate := thisRef.rate
	if rate <= 0 {
		rate = 16000
	}
	return int(max(thisRef.Size-44, 0) / rate)
}

// byteRate is a WAV file's bytes a second, from its fmt chunk where the
// canonical header has it; 0 when it does not read.
func byteRate(path string) int64 {
	file, err := os.Open(path)
	if err != nil {
		return 0
	}
	defer file.Close()
	var header [32]byte
	if _, err := io.ReadFull(file, header[:]); err != nil || string(header[0:4]) != "RIFF" || string(header[12:16]) != "fmt " {
		return 0
	}
	return int64(binary.LittleEndian.Uint32(header[28:32]))
}

// Count is how many new and heard messages a box has.
func (thisRef Store) Count(tenantID, boxID string) (fresh, heard int) {
	messages, _ := thisRef.Messages(tenantID, boxID)
	for _, m := range messages {
		if m.New {
			fresh++
		} else {
			heard++
		}
	}
	return fresh, heard
}

// Heard moves a new message to the box's old/.
func (thisRef Store) Heard(m Message) error {
	if !m.New {
		return nil
	}
	old := filepath.Join(filepath.Dir(m.Path), "old")
	if err := os.MkdirAll(old, 0o700); err != nil {
		return err
	}
	return os.Rename(m.Path, filepath.Join(old, filepath.Base(m.Path)))
}

// Delete removes a message.
func (thisRef Store) Delete(m Message) error { return os.Remove(m.Path) }
