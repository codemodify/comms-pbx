"""comms-pbx's pre-try gate in desk (goframework tools/pretry.py): pbxd on
its Unix socket and ws://127.0.0.1:47444, pbxctl, pbx-wui on
127.0.0.1:47480, pbx-gui and pbx-tui (in a real terminal window) on the
socket. A tenant; each UI is given an extension of its own by pbxctl and
lists it: the page as a provider who signs in, the window and the terminal
as the machine's administrator (pbxd lets the socket's user in without
signing in). In each a delete asks with Cancel (the window's No) the
default (goframework R211, the owner 2026-11-20: every destructive
question defaults to No): Enter keeps the extension, Delete (the window's
Yes) deletes it. The window's first size fits the screen, frame included;
Alt+X quits the terminal UI (the owner, 2026-11-18).

    python3 ~/go/src/goframework.io/tools/pretry.py comms-pbx
"""

import json
import time

DAEMON_WS, WUI_PORT = 47444, 47480
PAGE = f"http://127.0.0.1:{WUI_PORT}/"
PASSWORD = "smoke-password-1"
EXTENSION = {"id": "acme-ext-201", "kind": "extension", "name": "Reception", "number": "201", "extension": {}}
GUI_EXTENSION = {"id": "acme-ext-202", "kind": "extension", "name": "Front desk", "number": "202", "extension": {}}
TUI_EXTENSION = {"id": "acme-ext-203", "kind": "extension", "name": "Back office", "number": "203", "extension": {}}


def node(gui, name, role_part):
    """The object named name whose role has role_part, drawn (a box), or None."""
    found = [n for n in gui.find(name) if role_part in n["role"] and n["box"][2] > 0]
    return found[-1] if found else None


def click_node(s, gui, name, role_part):
    """A click in the middle of the object named name, where the window draws it."""
    found = s.wait(f"{name!r} drawn", lambda: node(gui, name, role_part), timeout=10)
    x, y, w, h = found["box"]
    gui.click(x + w // 2, y + h // 2)


def first_window_fits(s, gui):
    """The first window wholly on the screen, the desktop's frame included
    (goframework R248), as commander's gate checks it."""
    sw, sh = s.screen
    x, y, w, h = gui.window()["frame"]
    s.check(x >= 0 and y >= 0 and x + w <= sw and y + h <= sh, f"the first window, frame included, within the {sw}x{sh} screen",
            seen={"frame": (x, y, w, h), "client": gui.window()["client"]})


def button_picture(s, gui, name, pad=4):
    """A fresh picture of the button named name and just round it (pad
    logical pixels more each way), in the output's pixels."""
    found = node(gui, name, "button")
    if found is None:
        raise AssertionError(f"no button {name!r}")
    time.sleep(0.5)  # the focus's repaint
    frame = s.session.shot()
    cx, cy = gui.window()["client"][:2]
    x, y, w, h = found["box"]
    scale = s.scale
    return frame.crop((cx + x - pad) * scale, (cy + y - pad) * scale, (cx + x + w + pad) * scale, (cy + y + h + pad) * scale)


def changed(a, b):
    """The pixels that differ clearly between two pictures of one button."""
    if (a.width, a.height) != (b.width, b.height):
        return a.width * a.height
    count = 0
    for at in range(0, len(a.rgba), 4):
        if max(abs(a.rgba[at + i] - b.rgba[at + i]) for i in range(3)) > 40:
            count += 1
    return count


def ring_moves(s, gui, focused_before, resting_before, focused_after, resting_after, what):
    """The focus ring (whatever the look draws for the focus: commander's
    gate counts an accent's pixels; the window's default look here draws
    no accent ring) went from one button to the other: each button looks
    clearly different with the focus and without it (goframework R346)."""
    left, came = changed(focused_before, resting_after), changed(resting_before, focused_after)
    s.note(f"focus ring, {what}: {left} pixels changed on the button it left, {came} on the one it came to")
    s.check(left > 20 and came > 20, f"the focus drawn on the focused button alone ({what}, R346)", seen={"left": left, "came": came})


def smoke(s):
    home = s.home("pbx", runtime=True)
    config = home.folder / ".config" / "comms-pbx"
    config.mkdir(parents=True, exist_ok=True)
    socket = f"unix://{home.runtime}/comms-pbx/pbxd.sock"
    (config / "pbxd.json").write_text(json.dumps({
        "listen": [socket, f"ws://127.0.0.1:{DAEMON_WS}/clients"],
        "wui": {"listen": f"127.0.0.1:{WUI_PORT}"},
        "sip": {"listen": ["udp://127.0.0.1:45060", "tcp://127.0.0.1:45060"], "domain": "pbx.test"}}))
    (config / "pbx-wui.json").write_text(json.dumps({"listen": f"127.0.0.1:{WUI_PORT}", "daemon": f"ws://127.0.0.1:{DAEMON_WS}/clients"}))

    with s.step("pbxd starts in an empty home", critical=True):
        s.program("pbxd", "pbxd", home=home)
        s.wait_port(DAEMON_WS)
    with s.step("pbxctl on the socket: a tenant, an extension, a provider", critical=True):
        s.run("pbxctl", ["tenants", "add", "--slug", "acme", "--name", "Acme Inc."], home=home)
        s.run("pbxctl", ["objects", "put", "--tenant", "acme"], home=home, stdin=json.dumps(EXTENSION))
        s.run("pbxctl", ["users", "add", "--login", "root", "--role", "provider"], home=home, stdin=PASSWORD + "\n")
    with s.step("pbx-wui starts", critical=True):
        s.program("pbx-wui", "pbx-wui", home=home)
        s.wait_port(WUI_PORT)
    page = None
    with s.step("web: the provider signs in; the objects page lists the extension", critical=True):
        page = s.browser().open(PAGE)
        page.wait("the sign-in form", "!!document.querySelector('#login')", timeout=20)
        page.eval(f"document.querySelector('#login').value = 'root'; document.querySelector('#password').value = {json.dumps(PASSWORD)}; "
                  "document.querySelector('#login').form.requestSubmit(); true")
        page.wait("the tabs", "document.querySelectorAll('#tabs [role=tab]').length > 0", timeout=20)
        page.wait("the extension listed", "[...document.querySelectorAll('td')].some(td => td.textContent === 'Reception')", timeout=20)
        page.fits("the objects page")
        page.shot("objects")
    with s.step("web: Delete asks with Cancel focused; Enter keeps the extension; Delete deletes it (R211)"):
        page.eval("[...document.querySelectorAll('td')].find(td => td.textContent === 'Reception').click(); true")
        page.wait("the editor", "document.querySelector('#dialog').open")
        page.eval("[...document.querySelectorAll('#dialog-buttons button')].find(b => b.textContent === 'Delete').click(); true")
        page.wait("the question, Cancel focused", "document.querySelector('#confirm').open && document.activeElement?.id === 'confirm-cancel'")
        page.shot("delete-asked")
        page.key("Enter")
        page.wait("the question gone", "!document.querySelector('#confirm').open")
        page.wait("the editor still open, the extension kept", "document.querySelector('#dialog').open && [...document.querySelectorAll('td')].some(td => td.textContent === 'Reception')")
        page.eval("[...document.querySelectorAll('#dialog-buttons button')].find(b => b.textContent === 'Delete').click(); true")
        page.wait("asked again", "document.querySelector('#confirm').open")
        page.click("#confirm-delete")
        page.wait("the extension gone", "![...document.querySelectorAll('td')].some(td => td.textContent === 'Reception')", timeout=15)
    with s.step("web: no console error or uncaught exception"):
        page.check_errors("the page")

    gui = None
    with s.step("pbxctl: the window's extension", critical=True):
        s.run("pbxctl", ["objects", "put", "--tenant", "acme"], home=home, stdin=json.dumps(GUI_EXTENSION))
    with s.step("GUI: on the socket as the local administrator; the objects page lists the extension; the first window fits, frame included", critical=True):
        gui = s.gui("gui", "pbx-gui", ["--daemon", socket], home=home)
        s.wait("the local administrator", lambda: any("the local administrator" in t for t in gui.texts()), timeout=20,
               seen=lambda: gui.texts()[:40])
        s.wait("the extension listed", lambda: node(gui, "Front desk", "cell"), timeout=20, seen=lambda: gui.texts()[:60])
        gui.dump("objects")
        gui.shot("objects")
        first_window_fits(s, gui)
    with s.step("GUI: Delete asks with No (the safe answer) focused, the focus drawn on it; Return keeps the extension; Tab and Return (Yes) delete it (R211)"):
        click_node(s, gui, "Front desk", "cell")
        s.wait("the row selected", lambda: any("Front desk" in (n["name"] or "") and "selected" in n["states"] for n in gui.find("Front desk", exact=False)),
               timeout=10, seen=lambda: gui.find("Front desk", exact=False))
        gui.press("Delete")
        s.wait("the question, No focused", lambda: (lambda n: n if n and "focused" in n["states"] else None)(node(gui, "No", "button")),
                    timeout=10, seen=lambda: [(n["name"], n["role"], n["states"]) for n in gui.tree() if "button" in n["role"]])
        s.check(node(gui, "Yes", "button") is not None, "the question's Yes", seen=gui.texts()[-20:])
        gui.dump("delete-asked")
        no_focused, yes_resting = button_picture(s, gui, "No"), button_picture(s, gui, "Yes")
        gui.shot("delete-asked", window="all")
        gui.key("Return")
        s.wait("the question gone", lambda: node(gui, "Yes", "button") is None, timeout=10)
        time.sleep(1)
        s.check(node(gui, "Front desk", "cell") is not None, "Return answered No: the extension still listed")
        s.check("Front desk" in s.run("pbxctl", ["objects", "list", "--tenant", "acme"], home=home), "and still in pbxd")
        gui.press("Delete")
        s.wait("asked again", lambda: node(gui, "Yes", "button"), timeout=10)
        s.check("focused" in node(gui, "No", "button")["states"], "No focused again")
        gui.key("Tab")  # from No to Yes: the focus goes, and its ring with it
        s.wait("Yes focused", lambda: (lambda n: n and "focused" in n["states"])(node(gui, "Yes", "button")), timeout=10)
        no_resting, yes_focused = button_picture(s, gui, "No"), button_picture(s, gui, "Yes")
        for name, picture in (("no-focused", no_focused), ("yes-resting", yes_resting), ("no-after-tab", no_resting), ("yes-focused", yes_focused)):
            picture.write_png(s.out / f"gui-button-{name}.png")
        gui.shot("delete-yes-focused", window="all")
        ring_moves(s, gui, no_focused, yes_resting, yes_focused, no_resting, "Tab from No to Yes")
        gui.key("Return")
        s.wait("the extension gone", lambda: node(gui, "Front desk", "cell") is None, timeout=15)
        s.check("Front desk" not in s.run("pbxctl", ["objects", "list", "--tenant", "acme"], home=home), "gone from pbxd")
        gui.shot("deleted")

    tui = None
    with s.step("pbxctl: the terminal's extension", critical=True):
        s.run("pbxctl", ["objects", "put", "--tenant", "acme"], home=home, stdin=json.dumps(TUI_EXTENSION))
    with s.step("TUI: on the socket as the local administrator; the objects list has the extension", critical=True):
        tui = s.terminal("tui", ["pbx-tui", "--daemon", socket], home=home, size=(1280, 720))
        s.wait("the objects page", lambda: all(w in tui.screen_text() for w in ("the local administrator", "Kinds", "Extensions", "Back office", "203")),
               timeout=20, seen=lambda: tui.screen_text()[:600])
        tui.shot("objects")
    with s.step("TUI: Delete asks with Cancel the default; Enter keeps the extension; Delete deletes it (R211)"):
        tui.key("Return")  # from the kinds into the objects, on the extension
        tui.key("Delete")
        s.wait("the question", lambda: 'Delete extension "Back office"?' in tui.screen_text() and "Cancel" in tui.screen_text(), timeout=10,
               seen=lambda: tui.screen_text()[-600:])
        tui.shot("delete-asked")
        tui.key("Return")
        s.wait("the question gone", lambda: 'Delete extension "Back office"?' not in tui.screen_text(), timeout=10)
        time.sleep(1)
        s.check("Back office" in tui.screen_text(), "Enter answered Cancel: the extension still listed")
        s.check("Back office" in s.run("pbxctl", ["objects", "list", "--tenant", "acme"], home=home), "and still in pbxd")
        tui.key("Delete")
        s.wait("asked again", lambda: 'Delete extension "Back office"?' in tui.screen_text(), timeout=10)
        tui.key("Tab")  # from Cancel to Delete
        tui.key("Return")
        s.wait("the extension gone", lambda: "Back office" not in tui.screen_text(), timeout=15)
        s.check("Back office" not in s.run("pbxctl", ["objects", "list", "--tenant", "acme"], home=home), "gone from pbxd")
        tui.shot("deleted")
    with s.step("TUI: Alt+X (every suite TUI's quit) quits"):
        tui.key("x", mods=["alt"])
        s.wait("ended", lambda: not tui.alive() or not tui.windows(), timeout=10)
