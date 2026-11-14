package main

import (
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	httpserver "goframework.io/networking-http-server"
	disk "goframework.io/vfs-source-disk"
)

// --sign-in is taken out of the arguments wherever it is, and turns
// sign-in on; without it, off (the default, the owner 2026-11-14).
func TestSignInFlag(t *testing.T) {
	for _, test := range []struct {
		args []string
		rest string
		on   bool
	}{
		{nil, "", false},
		{[]string{"open"}, "open", false},
		{[]string{"--sign-in"}, "", true},
		{[]string{"--sign-in", "link"}, "link", true},
		{[]string{"open", "--sign-in"}, "open", true},
	} {
		rest, on := signInFlag(test.args)
		if strings.Join(rest, " ") != test.rest || on != test.on {
			t.Errorf("%q: %q %v, want %q %v", test.args, rest, on, test.rest, test.on)
		}
	}
}

// pageAddress: where a link points for each listen address and scheme.
func TestPageAddress(t *testing.T) {
	for _, c := range []struct{ scheme, listen, want string }{
		{"http", "127.0.0.1:7480", "http://127.0.0.1:7480/"},
		{"http", "0.0.0.0:7480", "http://127.0.0.1:7480/"},
		{"https", ":443", "https://127.0.0.1:443/"},
		{"http", "[::1]:7480", "http://[::1]:7480/"},
		{"http", "localhost:7480", "http://localhost:7480/"},
	} {
		if got := pageAddress(c.scheme, c.listen); got != c.want {
			t.Errorf("%s %s: %s, want %s", c.scheme, c.listen, got, c.want)
		}
	}
}

// captured runs do with os.Stdout going to a pipe, and returns what it
// printed.
func captured(t *testing.T, do func() error) string {
	t.Helper()
	reader, writer, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	saved := os.Stdout
	os.Stdout = writer
	failed := do()
	os.Stdout = saved
	writer.Close()
	data, _ := io.ReadAll(reader)
	if failed != nil {
		t.Fatal(failed)
	}
	return string(data)
}

// link and open with sign-in off give the page's plain address (no key
// made, nothing written in the runtime folder); with sign-in on, link
// prints a launch link signed with pbx-wui.key (0600), which a Launch
// holding the key takes once.
func TestTheLinkCommandsBothWays(t *testing.T) {
	places := disk.Places{Runtime: filepath.Join(t.TempDir(), "run")}
	var opened []string
	saved := openAddress
	openAddress = func(address string) error { opened = append(opened, address); return nil }
	defer func() { openAddress = saved }()

	off := Config{Listen: "0.0.0.0:7480"}
	if got := captured(t, func() error { return giveLink("link", places, off) }); got != "http://127.0.0.1:7480/\n" {
		t.Errorf("link with sign-in off: %q", got)
	}
	if err := giveLink("open", places, off); err != nil || len(opened) != 1 || opened[0] != "http://127.0.0.1:7480/" {
		t.Errorf("open with sign-in off: %v %q", err, opened)
	}
	if _, err := os.Stat(places.Runtime); !os.IsNotExist(err) {
		t.Errorf("the runtime folder with sign-in off: %v, want nothing made", err)
	}

	// the server's Launch first, as when pbx-wui runs: a link made before
	// it is refused
	key, err := launchKey(places)
	if err != nil {
		t.Fatal(err)
	}
	if info, err := os.Stat(filepath.Join(places.Runtime, KeyFile)); err != nil || info.Mode().Perm() != 0o600 {
		t.Fatalf("the key: %v %v", info, err)
	}
	launch, err := httpserver.NewLaunch(httpserver.LaunchSettings{Cookie: "pbx-wui-7480", Key: key})
	if err != nil {
		t.Fatal(err)
	}
	on := Config{Listen: "127.0.0.1:7480", SignIn: true}
	link := strings.TrimSpace(captured(t, func() error { return giveLink("link", places, on) }))
	if !strings.HasPrefix(link, "http://127.0.0.1:7480/?"+httpserver.LaunchParameter+"=") {
		t.Fatalf("link with sign-in on: %q", link)
	}
	for i, want := range []int{http.StatusOK, http.StatusUnauthorized} {
		recorder := httptest.NewRecorder()
		launch.Require(http.NotFoundHandler()).ServeHTTP(recorder, httptest.NewRequest("GET", link, nil))
		if recorder.Code != want {
			t.Errorf("the command's link, use %d: %d, want %d", i+1, recorder.Code, want)
		}
	}
}

// open's page is the user's alone, refreshes to the link, escaped, and
// replaces the one before.
func TestTheOpenPage(t *testing.T) {
	folder := filepath.Join(t.TempDir(), "run")
	for _, link := range []string{"http://127.0.0.1:7480/?launch=first", `http://127.0.0.1:7480/?launch=a&b="<c>"`} {
		page, err := writeOpenPage(folder, link)
		if err != nil {
			t.Fatal(err)
		}
		info, err := os.Stat(page)
		if err != nil || info.Mode().Perm() != 0o600 {
			t.Fatalf("the page: %v %v", info, err)
		}
		data, _ := os.ReadFile(page)
		escaped := strings.NewReplacer("&", "&amp;", `"`, "&quot;", "<", "&lt;", ">", "&gt;").Replace(link)
		if !strings.Contains(string(data), `content="0;url=`+escaped+`"`) || strings.Contains(string(data), "<c>") {
			t.Errorf("the page for %s: %s", link, data)
		}
	}
}
