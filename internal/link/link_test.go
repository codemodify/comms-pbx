//go:build !windows

package link

import (
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/codemodify/comms-pbx/pbxapi"
)

// TestTokensAreKeptForTheirUserAlone: SaveToken writes the tokens file
// atomically through vfs-source-disk (R32), readable by its user alone,
// in a folder only they enter; Token reads it back, "" forgets it.
func TestTokensAreKeptForTheirUserAlone(t *testing.T) {
	// a home of the test's own: UserPlaces keeps State in ~/.data
	// (goframework vfs-source-disk 8ca9fc0), the XDG variables move nothing
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	if Token("ws://127.0.0.1:7444/clients") != "" {
		t.Fatal("a token before any was saved")
	}
	if err := SaveToken("ws://127.0.0.1:7444/clients", "first"); err != nil {
		t.Fatal(err)
	}
	if err := SaveToken("unix:///run/pbxd.sock", "second"); err != nil {
		t.Fatal(err)
	}
	if got := Token("ws://127.0.0.1:7444/clients"); got != "first" {
		t.Fatalf("the token kept: %q", got)
	}
	path := filepath.Join(home, ".data", "comms-pbx", "tokens.json")
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0o600 {
		t.Fatalf("tokens.json's mode %v, want 0600", info.Mode().Perm())
	}
	folder, err := os.Stat(filepath.Dir(path))
	if err != nil || folder.Mode().Perm() != 0o700 {
		t.Fatalf("its folder: %v, %v", folder.Mode().Perm(), err)
	}
	entries, _ := os.ReadDir(filepath.Dir(path))
	if len(entries) != 1 {
		t.Fatalf("beside tokens.json: %v (a temporary file left?)", entries)
	}
	if err := SaveToken("ws://127.0.0.1:7444/clients", ""); err != nil {
		t.Fatal(err)
	}
	if Token("ws://127.0.0.1:7444/clients") != "" || Token("unix:///run/pbxd.sock") != "second" {
		t.Fatal("forgetting one token")
	}
}

// TestWhatMoved: the tenants whose version moved on, came or went, sorted;
// none for a value as it was.
func TestWhatMoved(t *testing.T) {
	for _, c := range []struct {
		before, after pbxapi.Versions
		want          []string
	}{
		{nil, pbxapi.Versions{"a": 5}, []string{"a"}},
		{pbxapi.Versions{"a": 5}, pbxapi.Versions{"a": 5}, nil},
		{pbxapi.Versions{"a": 5}, pbxapi.Versions{"b": 1, "a": 6}, []string{"a", "b"}},
		{pbxapi.Versions{"a": 6, "b": 1}, pbxapi.Versions{"b": 1}, []string{"a"}},
		{pbxapi.Versions{"": 3}, pbxapi.Versions{}, []string{""}},
	} {
		if got := moved(c.before, c.after); !slices.Equal(got, c.want) {
			t.Errorf("moved(%v, %v) = %q, want %q", c.before, c.after, got, c.want)
		}
	}
	if len(statesParts(func(string, []string) {})) != len(pbxapi.States) {
		t.Error("a part for each state")
	}
}
