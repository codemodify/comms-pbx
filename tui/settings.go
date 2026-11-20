package main

import (
	"path/filepath"

	ui "goframework.io/terminal-ui"
	widgets "goframework.io/terminal-ui-widgets"
	"goframework.io/terminal-ui-widgets/owntheme"
	disk "goframework.io/vfs-source-disk"
)

// The terminal's theme is the program's own, as the window's is (the
// GUI's Settings › Appearance): Light, the default, or Dark (the owner,
// 2026-11-18: a TUI offers exactly those two), picked in Settings on the
// top line, applied at once and kept in
// ~/.config/comms-pbx/pbx-tui-theme.json, through
// terminal-ui-widgets/owntheme.

// themeFileName is the file the theme picked is kept in, in comms-pbx's
// settings folder.
const themeFileName = "pbx-tui-theme.json"

// themeFile is where the theme picked is kept; "" where the folder is not
// known (the pick then holds for the run).
func themeFile() string {
	places, err := disk.UserPlaces("comms-pbx")
	if err != nil || places.Config == "" {
		return ""
	}
	return filepath.Join(places.Config, themeFileName)
}

// openSettings opens Settings over the pages, as the window opens its
// own: Appearance, the theme of this program alone, applied at once and
// kept.
func (thisRef *tui) openSettings() {
	page := owntheme.New(thisRef.app, thisRef.themePath, "comms-pbx")
	page.Note().SetText("A theme picked here is this terminal UI's alone and applies at once. Until one is picked, comms-pbx is light.")
	tabs := widgets.NewTabs()
	tabs.AddTab("Appearance", page)
	var dialog *widgets.Dialog
	done := widgets.NewButton("Close", func() { dialog.Close() })
	done.SetPrimary(true)
	dialog = widgets.ShowDialog(thisRef.app, "comms-pbx settings", tabs, done)
	dialog.SetWidth(ui.Cells(60))
}
