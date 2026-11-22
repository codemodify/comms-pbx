"""comms-pbx on Windows 11, run by goframework's tools/pretry.py --steps
w11 (its docstring says what `s` gives): pbxd in a fresh home in the
desktop session, on its Unix socket (in the runtime folder: %TEMP%'s
comms-pbx) and ws://127.0.0.1:47444; pbxctl on the socket makes a tenant
and an extension; pbx-gui opens within the screen as the local
administrator with the extension listed; its Delete asks with No focused;
Return keeps the extension; asked again, No's focus is shown (the
Tab-diff: No's pixels change when Tab takes the focus to Yes, and Yes's
then) and Escape keeps it; Settings in a window of its own, within the
screen, wearing the owner's frame with one caption (R370), and Escape
closes it (R373); pbx-tui in
Windows' default terminal
(Windows Terminal: its picture); pbx-wui's page in w11's Edge.

    python3 ~/go/src/goframework.io/tools/pretry.py comms-pbx --steps w11
"""

import json
import time

DAEMON_WS, WUI_PORT = 47444, 47480
PAGE = f"http://127.0.0.1:{WUI_PORT}/"
EXTENSION = {"id": "acme-ext-202", "kind": "extension", "name": "Front desk", "number": "202", "extension": {}}


def terminal(s, program, home, args=()):
    """A terminal UI started as a person starts it (Start-Process: a console
    program gets Windows' default terminal, Windows Terminal on Windows 11),
    in the desktop session; its pid and its terminal's window, once drawn."""
    argument = f" -ArgumentList '{' '.join(args)}'" if args else ""
    code, out = s.call("powershell.exe", ["-NoProfile", "-Command",
                                          f"(Start-Process -FilePath '{s.bins}\\{program}.exe'{argument} -PassThru).Id"], home=home)
    s.check(code == 0 and out.strip().isdigit(), f"{program} started", out[-300:])
    pid = int(out.strip())

    def window():
        hosts = [int(p) for p in s.ps("(Get-Process WindowsTerminal, conhost -ErrorAction SilentlyContinue).Id").split()]
        found = [w for w in s.windows(hosts) if w["frame"][2] > 200]
        return found[-1] if found else None
    w = s.wait("its terminal's window", window, timeout=30)
    time.sleep(3)  # its first screen drawn
    alive = s.ps(f"if (Get-Process -Id {pid} -ErrorAction SilentlyContinue) {{ 'alive' }}")
    s.check("alive" in alive, f"{program} runs in its terminal")
    s.note(f"{program}: in {w['caption']!r} at {w['frame']}")
    return {"pid": pid, **w}


def smoke(s):
    home = s.home("pbx")
    socket = "unix://" + home.folder.replace("\\", "/") + "/AppData/Local/Temp/comms-pbx/pbxd.sock"
    gui = None

    def ctl(*args, stdin=""):
        return s.run("pbxctl", args, home=home, stdin=stdin)

    with s.step("pbxd starts in a fresh home, on its socket and ws://", critical=True):
        s.write_file(rf"{home.folder}\.config\comms-pbx\pbxd.json", json.dumps({
            "listen": [socket, f"ws://127.0.0.1:{DAEMON_WS}/clients"],
            "wui": {"listen": f"127.0.0.1:{WUI_PORT}"},
            "sip": {"listen": ["udp://127.0.0.1:45060", "tcp://127.0.0.1:45060"], "domain": "pbx.test"}}))
        s.write_file(rf"{home.folder}\.config\comms-pbx\pbx-wui.json",
                     json.dumps({"listen": f"127.0.0.1:{WUI_PORT}", "daemon": f"ws://127.0.0.1:{DAEMON_WS}/clients"}))
        s.program("pbxd", "pbxd", home=home)
        s.wait_port(DAEMON_WS, timeout=30)
    with s.step("pbxctl on the socket: a tenant and an extension", critical=True):
        ctl("tenants", "add", "--slug", "acme", "--name", "Acme Inc.")
        ctl("objects", "put", "--tenant", "acme", stdin=json.dumps(EXTENSION))

    def row():
        return [n for n in gui.find("Front desk") if n["box"][2] > 0 and n["path"][0] == 0]

    with s.step("GUI: on the socket as the local administrator, the extension listed", critical=True, timeout=90):
        gui = s.gui("gui", "pbx-gui", home=home)
        s.wait("the local administrator", lambda: any("the local administrator" in t for t in gui.texts()), timeout=30,
               seen=lambda: gui.texts()[:40])
        s.wait("the extension listed", row, timeout=20, seen=lambda: gui.texts()[:60])
        gui.dump("objects")
    with s.step("GUI: its window fits the screen"):
        gui.shot("objects")

    def question():
        """The question's No and Yes, where the window draws them."""
        return ([n for n in gui.find("No", "button") if n["box"][2] > 0],
                [n for n in gui.find("Yes", "button") if n["box"][2] > 0])

    def ask():
        """The extension's row picked, Delete pressed; once the question
        shows with No focused, its window."""
        x, y, w, h = s.wait("the row", row, timeout=10)[0]["box"]
        gui.click(x + w // 2, y + h // 2)
        delete = s.wait("Delete", lambda: [n for n in gui.find("Delete", "button") if n["path"][0] == 0 and "sensitive" in n["states"]],
                        timeout=10, seen=lambda: [(n["name"], n["states"]) for n in gui.find("Delete")])
        gui.act(delete[0])
        s.wait("the question", lambda: all(question()), timeout=10, seen=lambda: gui.texts()[-12:])
        s.wait("No focused", lambda: question()[0] and "focused" in question()[0][0]["states"], timeout=10,
               seen=lambda: [(n["name"], n["states"]) for n in gui.find("No") + gui.find("Yes")])
        time.sleep(0.5)  # the frame drawn
        windows = gui.windows()
        index = question()[0][0]["path"][0]
        return windows[index] if index < len(windows) else gui.window()

    def kept(how):
        s.wait("the question gone", lambda: not any(question()), timeout=10, seen=lambda: gui.texts()[-8:])
        time.sleep(1)
        s.check(row(), f"{how}: the extension still listed", gui.texts()[:30])
        s.check("Front desk" in ctl("objects", "list", "--tenant", "acme"), f"{how}: and still in pbxd")

    with s.step("GUI: Delete asks, No focused; Return keeps the extension", timeout=90):
        w = ask()
        gui.shot("delete-asked", window="all")
        gui.key("Return", window=w)
        kept("Return")
    with s.step("GUI: Delete again: No shows its focus as the question opens (the Tab-diff: its pixels change when "
                "Tab takes the focus to Yes, and Yes's then); Escape keeps the extension", timeout=90):
        w = ask()
        no, yes = question()
        gui.focus_ring(no[0], yes[0], window=w)
        gui.key("Escape", window=w)
        kept("Escape")

    with s.step("GUI: Settings opens a window of its own within the screen, in the owner's frame with one caption (goframework R370); Escape closes it (R373)", timeout=90):
        gui.press("Settings")
        s.wait("Settings' window", lambda: len(gui.windows()) == 2, timeout=15, seen=lambda: [(w["caption"], w["frame"]) for w in gui.windows()])
        time.sleep(1)  # its first frame drawn
        main = gui.window()
        settings = next(w for w in gui.windows() if w["id"] != main["id"])
        gui.dump("settings")
        gui.shot("settings", window="all")
        sw, sh = s.screen
        ax, ay, aw, ah = s.area
        x, y, w, h = settings["frame"]
        s.check(x >= ax and y >= ay and x + w <= ax + aw and y + h <= ay + ah and w <= sw and h <= sh,
                "the Settings window within the screen's work area", {"frame": settings["frame"], "area": s.area})
        index = gui.windows().index(next(v for v in gui.windows() if v["id"] == settings["id"]))
        tree = [n for n in gui.tree() if n["path"][0] == index]
        closes = [n for n in tree if n["name"] == "Close" and "button" in n["role"] and n["box"][2] > 0]
        titles = [n for n in tree if n["role"] == "title bar"]
        s.note(f"Settings: frame {settings['frame']}, client {settings['client']}, {len(titles)} title bar(s), "
               f"{len(closes)} Close button(s) (the caption's and its own), {len([n for n in tree if n['name'] == 'comms-pbx settings'])} node(s) named its title")
        s.check(len(titles) <= 1 and len([c for c in closes if c["box"][1] < 60]) == 1,
                "one caption: one title bar, one Close in it", {"title bars": len(titles), "Closes": [c["box"] for c in closes]})
        gui.key("Escape", window=settings)  # goframework R373: Escape closes it, as its close control does
        s.wait("Escape closes Settings (R373)", lambda: len(gui.windows()) == 1, timeout=10,
               seen=lambda: [(w["caption"], w["frame"]) for w in gui.windows()])

    with s.step("TUI: the terminal UI opens in Windows' terminal (Windows Terminal, the default)", timeout=90):
        tui = terminal(s, "pbx-tui", home)
        s.shot("tui-main", box=tui["frame"])

    with s.step("web: the page opens in Edge", timeout=180):
        s.program("wui", "pbx-wui", home=home)
        s.wait_port(WUI_PORT, timeout=30)
        dom = s.page(PAGE, "wui-main")
        s.check('id="login"' in dom or 'id="tabs"' in dom, "the page's sign-in or its tabs", dom[:600])
