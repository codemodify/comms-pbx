package main

import (
	"os"
	"path/filepath"
	"runtime"

	widgets "goframework.io/desktop-ui-widgets"
	"goframework.io/desktop-ui-widgets/owntheme"
	"goframework.io/desktop-ui/style"
	disk "goframework.io/vfs-source-disk"
)

// The look. Every desktop-ui program shares the person's look.json; the
// window may have a theme of its own over it, picked in Settings ›
// Appearance (goframework R218's desktop-ui-widgets/owntheme), kept in a
// file of pbx-gui's own. Until one is picked, or the shared one chosen
// there, the window is Breeze light: the owner's light default for every
// suite app (2026-11-15), whatever look.json says.

// themeFileName is the window's theme file, in comms-pbx's settings folder.
const themeFileName = "pbx-gui-theme.json"

// themeFile is where the window keeps its own theme:
// ~/.config/comms-pbx/pbx-gui-theme.json on Linux; "" where the folder is
// not known (a pick then holds for the run).
func themeFile() string {
	places, err := disk.UserPlaces("comms-pbx")
	if err != nil || places.Config == "" {
		return ""
	}
	return filepath.Join(places.Config, themeFileName)
}

// startTheme is the theme the window starts with: the one its file keeps
// (a pack of its own, or none: the shared theme), else Breeze light.
func startTheme(path string) style.ThemeOverride {
	if path != "" {
		if _, err := os.Stat(path); err == nil {
			if kept, err := style.LoadThemeOverride(path); err == nil {
				return kept
			}
		}
	}
	return style.ThemeOverride{Pack: lightPack()}
}

// lightPack is Breeze light ("breeze6") wherever the build links it (every
// system, through desktop-ui-themes-all), else the system's own light
// look, else any light pack; "" when the build has none.
func lightPack() string {
	candidates := []string{"breeze6"}
	switch runtime.GOOS {
	case "windows":
		candidates = append(candidates, "fluent", "win10")
	case "darwin":
		candidates = append(candidates, "tahoe", "bigsur")
	default:
		candidates = append(candidates, "adwaita", "breeze")
	}
	for _, name := range candidates {
		if pack, ok := style.LoadTheme(name); ok && pack.Palette == style.ThemeLight {
			return pack.Name
		}
	}
	for _, pack := range style.ListThemes() {
		if pack.Palette == style.ThemeLight {
			return pack.Name
		}
	}
	return ""
}

// openSettings opens Settings in a window of its own: Appearance, the
// theme of this window alone (owntheme's page, every theme the build
// has). A second click opens it afresh.
func (thisRef *gui) openSettings() {
	if thisRef.closeSettings != nil {
		thisRef.closeSettings()
	}
	page := owntheme.New(thisRef.app, thisRef.themePath, "comms-pbx")
	note := widgets.NewLabel("A theme picked here is this window's alone and applies at once. Until one is picked, comms-pbx is in Breeze light.")
	note.Tone, note.Wrap = widgets.ToneMuted, true
	appearance := widgets.NewColumn(note).WithGap(8)
	appearance.AddFlex(page.Component(), 1)
	tabs := widgets.NewTabView(widgets.Tab{Title: "Appearance", Content: widgets.NewPad(10, appearance)})
	var closeIt func()
	done := widgets.NewButton("Close", func() {
		if closeIt != nil {
			closeIt()
		}
	})
	done.Primary = true
	content := widgets.NewColumn(tabs, widgets.NewRow(widgets.NewStretch(), done)).WithGap(8)
	content.AddFlex(tabs, 1)
	box := widgets.NewBox(widgets.BackgroundWindow, content).WithPadding(12, 12, 12, 12)
	closed, ok := thisRef.window.OpenDialogWindow("comms-pbx settings", 560, 480, box, func() {
		if closeIt != nil {
			closeIt()
		}
	})
	if !ok {
		return
	}
	closeIt = func() {
		closed()
		thisRef.closeSettings = nil
	}
	thisRef.closeSettings = closeIt
}
