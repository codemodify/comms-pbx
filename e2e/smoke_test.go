// Package e2e runs comms-pbx's programs as they ship, in folders of their
// own, and uses them as people do.
package e2e

// The smoke test's host part (the owner, 2026-11-15: the pre-try gate,
// which is also the app's regression test): pbxd on its Unix socket in a
// home of its own, pbxctl adding a tenant and an extension, the terminal
// UI in a pseudo-terminal on the socket (the local administrator, no
// sign-in), the desktop UI's headless frame. Each step is small and named.
// The real window, the real terminal and the browser are the VM part:
// e2e/smoke/vm.py, run by goframework's tools/pretry.py.
//
// After every change: go test ./e2e/. Before a hand-off:
// python3 ~/go/src/goframework.io/tools/pretry.py comms-pbx.

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"goframework.io/app-plugin/apptest"
	"goframework.io/app-plugin/apptest/terminal"
	"goframework.io/terminal/terminaltest"
)

// step runs one named step as a subtest, so a failure names what broke;
// the steps after a failed one are skipped (they build on it).
func step(t *testing.T, name string, do func(t *testing.T)) {
	t.Helper()
	if t.Failed() {
		t.Run(name, func(t *testing.T) { t.Skip("an earlier step failed") })
		return
	}
	if !t.Run(name, do) {
		t.Fail()
	}
}

const extension = `{"id": "acme-ext-201", "kind": "extension", "name": "Reception", "number": "201", "extension": {}}`

func TestSmoke(t *testing.T) {
	top := t // what is started lives for the whole smoke, not for the step that starts it
	pbxd := apptest.Build(t, "../daemon")
	pbxctl := apptest.Build(t, "../ctl")
	tuiBinary := apptest.Build(t, "../tui")
	guiBinary := apptest.Build(t, "../gui")
	places := apptest.NewPlaces(t)
	socket := "unix://" + filepath.ToSlash(filepath.Join(places.Runtime, "comms-pbx", "pbxd.sock"))
	var tui *terminal.Terminal

	ctl := func(t *testing.T, stdin string, args ...string) string {
		t.Helper()
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		command := exec.CommandContext(ctx, pbxctl, append([]string{"--daemon", socket}, args...)...)
		command.Env, command.Stdin = places.Environ(), strings.NewReader(stdin)
		output, err := command.CombinedOutput()
		if err != nil {
			t.Fatalf("pbxctl %v: %v\n%s", args, err, output)
		}
		return string(output)
	}

	step(t, "pbxd starts in an empty home, on its socket", func(t *testing.T) {
		folder := filepath.Join(places.Config, "comms-pbx")
		os.MkdirAll(folder, 0o700)
		config, _ := json.Marshal(map[string]any{
			"listen": []string{socket},
			"sip":    map[string]any{"listen": []string{"tcp://" + apptest.Address(t)}, "domain": "pbx.test"},
		})
		if err := os.WriteFile(filepath.Join(folder, "pbxd.json"), config, 0o600); err != nil {
			t.Fatal(err)
		}
		apptest.Start(top, pbxd, apptest.Options{Env: places.Environ(), Addresses: []string{socket}})
	})
	step(t, "pbxctl on the socket: a tenant, an extension", func(t *testing.T) {
		ctl(t, "", "tenants", "add", "--slug", "acme", "--name", "Acme Inc.")
		ctl(t, extension, "objects", "put", "--tenant", "acme")
		if listed := ctl(t, "", "objects", "list", "--tenant", "acme"); !strings.Contains(listed, "Reception") {
			t.Fatalf("pbxctl objects list:\n%s", listed)
		}
	})
	step(t, "the terminal UI on the socket: the local administrator, the objects list with the extension", func(t *testing.T) {
		tui = terminal.Start(top, "tui", tuiBinary, terminal.Options{Env: places.Environ(), Args: []string{"--daemon", socket}})
		tui.In(t).WaitFor("the objects page", "the local administrator", "tenant acme", "Kinds", "Extensions", "Reception", "201")
		tui.Save("objects")
	})
	step(t, "the terminal UI: no keys of its own (the owner, 2026-11-20: the GUI has none): F2, F5, Ctrl+O, n, Insert, Delete, u, Ctrl+P do nothing", func(t *testing.T) {
		if strings.Contains(tui.Text(), "Command palette") || strings.Contains(tui.Text(), "F5 Refresh") {
			t.Fatalf("a key-hints line:\n%s", tui.Text())
		}
		tui.In(t).Key("enter") // from the kinds into the objects, on the extension
		before := tui.Text()
		for _, key := range []string{"f2", "f5", "ctrl+o", "n", "insert", "delete", "u", "ctrl+p"} {
			tui.In(t).Key(key)
			time.Sleep(150 * time.Millisecond)
			if now := tui.Text(); now != before {
				t.Fatalf("%s did something:\n%s", key, now)
			}
		}
	})
	step(t, "the terminal UI: the Delete button asks with Cancel focused; Enter keeps the extension; Delete deletes it (R211)", func(t *testing.T) {
		tui.In(t).WaitFor("the objects' buttons", "Used by", "Delete", "New")
		// the keyboard's way to the button: Shift+Tab from the objects to
		// New, again to Delete, Enter
		tui.In(t).Key("shift+tab", "shift+tab", "enter")
		tui.In(t).WaitFor("the question", `Delete extension "Reception"?`, "Cancel")
		tui.Save("delete-asked")
		cancel, del := buttons(t, tui)
		if cancel == del {
			t.Fatalf("Cancel and Delete look the same: %+v", cancel)
		}
		// Delete drawn in the accent (R363's PrimaryButton: Light's
		// ControlPrimary, bold on the accent's ground), not as a plain
		// button (no attribute, the controls' ground), while Cancel is the
		// default with the focus
		if del.Attributes&terminaltest.Bold == 0 {
			t.Fatalf("Delete drawn plain: %+v (Cancel %+v)", del, cancel)
		}
		tui.In(t).Key("enter")
		tui.In(t).WaitUntil("the question gone", func(screen string) bool { return !strings.Contains(screen, `Delete extension "Reception"?`) })
		if !strings.Contains(tui.Text(), "Reception") {
			t.Fatalf("Enter deleted the extension:\n%s", tui.Text())
		}
		if listed := ctl(t, "", "objects", "list", "--tenant", "acme"); !strings.Contains(listed, "Reception") {
			t.Fatalf("Enter deleted the extension in pbxd:\n%s", listed)
		}
		// the focus back on Delete, which asked: Enter asks again
		tui.In(t).Key("enter")
		tui.In(t).WaitFor("asked again", `Delete extension "Reception"?`)
		again, _ := buttons(t, tui)
		if again != cancel {
			t.Fatalf("Cancel's look changed: %+v, was %+v", again, cancel)
		}
		tui.In(t).Key("tab", "enter") // from Cancel to Delete
		tui.In(t).WaitUntil("the extension gone", func(screen string) bool { return !strings.Contains(screen, "Reception") })
		if listed := ctl(t, "", "objects", "list", "--tenant", "acme"); strings.Contains(listed, "Reception") {
			t.Fatalf("still in pbxd:\n%s", listed)
		}
		tui.Save("deleted")
	})
	step(t, "the terminal UI: Settings on the top line picks Dark, kept; Light the default", func(t *testing.T) {
		themeFile := filepath.Join(places.Config, "comms-pbx", "pbx-tui-theme.json")
		if _, err := os.Stat(themeFile); err == nil {
			t.Fatal("a theme kept before any was picked")
		}
		tui.In(t).Click("Settings")
		tui.In(t).WaitFor("Settings › Appearance", "comms-pbx settings", "Appearance", "Light", "Dark")
		tui.Save("settings")
		tui.In(t).Click("Dark")
		tui.In(t).WaitUntil("Dark kept", func(string) bool {
			data, _ := os.ReadFile(themeFile)
			return strings.Contains(string(data), `"dark"`)
		})
		tui.In(t).Click("Light")
		tui.In(t).WaitUntil("Light kept", func(string) bool {
			data, _ := os.ReadFile(themeFile)
			return strings.Contains(string(data), `"light"`)
		})
		tui.In(t).Click("Close")
		tui.In(t).WaitUntil("Settings closed", func(screen string) bool { return !strings.Contains(screen, "comms-pbx settings") })
	})
	step(t, "the terminal UI: Alt+X quits", func(t *testing.T) {
		if code := tui.In(t).Quit("alt+x"); code != 0 {
			t.Fatalf("exit code %d", code)
		}
	})
	step(t, "the desktop UI paints its first frame offscreen, on the socket", func(t *testing.T) {
		folder := t.TempDir()
		ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
		defer cancel()
		command := exec.CommandContext(ctx, guiBinary, "--headless", "--daemon", socket)
		command.Env, command.Dir = places.Environ(), folder
		if output, err := command.CombinedOutput(); err != nil {
			t.Fatalf("%v\n%s", err, output)
		}
		data, err := os.ReadFile(filepath.Join(folder, "pbx-gui.png"))
		if err != nil || len(data) < 1000 {
			t.Fatalf("the frame: %d bytes, %v", len(data), err)
		}
		if out := os.Getenv("SMOKE_OUT"); out != "" {
			os.MkdirAll(out, 0o755)
			os.WriteFile(filepath.Join(out, "gui-headless.png"), data, 0o644)
		}
	})
}

// buttons are the looks of the question's Cancel and Delete buttons (the
// first cell of each, on Cancel's row).
func buttons(t *testing.T, tui *terminal.Terminal) (cancel, del terminaltest.Style) {
	t.Helper()
	for row, line := range tui.Screen() {
		cells := []rune(line)
		at := strings.Index(string(cells), "Cancel")
		if at < 0 {
			continue
		}
		column := len([]rune(line[:at]))
		rest := string(cells[column:])
		after := strings.Index(rest, "Delete")
		if after < 0 {
			t.Fatalf("no Delete beside Cancel: %q", line)
		}
		return tui.Emulator().Cell(column, row).Style, tui.Emulator().Cell(column+len([]rune(rest[:after])), row).Style
	}
	t.Fatalf("no Cancel on the screen:\n%s", tui.Text())
	return cancel, del
}
