"""comms-pbx's pre-try gate in desk (goframework tools/pretry.py): a first
entry, the daemon and the web UI only (the GUI's and the TUI's steps to
come). pbxd on its Unix socket and ws://127.0.0.1:47444, pbx-wui on
127.0.0.1:47480, a tenant with one extension, a provider who signs in on
the page; a delete asks with Cancel the default (goframework R211, the
owner 2026-11-20: every destructive question defaults to No)."""

import json

DAEMON_WS, WUI_PORT = 47444, 47480
PAGE = f"http://127.0.0.1:{WUI_PORT}/"
PASSWORD = "smoke-password-1"
EXTENSION = {"id": "acme-ext-201", "kind": "extension", "name": "Reception", "number": "201", "extension": {}}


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
