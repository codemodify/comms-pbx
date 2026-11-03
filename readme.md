# comms-pbx

An IP PBX in Go, to replace Asterisk and FreePBX: one daemon (`pbxd`) and
three UIs (terminal, desktop, web) for admins, operators and users, built
on the local [goframework.io](https://goframework.io).

- What a PBX is and does: [docs/research/pbx.md](docs/research/pbx.md)
- What was decided, and the build plan: [docs/design.md](docs/design.md)
- What goframework.io lacks for it: [goframework-gaps.md](goframework-gaps.md)
- Pinned for later: [todo](todo)

## Status

- Milestone 1 (design D12): pbxd with its store (tenants, users,
  sessions, the audit log), sign-in and roles, `pbxapi` over goframework's
  application protocol, `pbxctl`.
- The PBX's configuration (milestone 5's first half, ahead of SIP: design
  D13): extensions, devices, trunks, DIDs, routes, classes of service,
  ring groups, IVRs, schedules, time conditions, announcements, voicemail,
  prompts, HTTP lookups and program nodes, checked as a whole and traced
  call by call.
- The terminal UI, `pbx-tui`: the PBX's objects (a JSON editor for every
  kind, "used by", delete), Check, Trace, Users, Audit, Tenants for
  providers, and each user's own page (do not disturb, forwarding,
  voicemail PIN, password); signs in over the network and keeps its
  token; refreshes as pbxd reports changes.
- The web UI, served by pbxd: the same pages as the terminal UI, in a
  browser (plain TypeScript on goframework's TypeScript client, its stubs
  generated from pbxapi; a strict Content-Security-Policy).
- The desktop UI, `pbx-gui`, on goframework's desktop-ui: the same pages
  in a window (Wayland, X11, Windows, macOS); `--headless` paints it into
  a PNG.
- The call engine (design D14): the call flow run against call legs,
  ring group strategies, IVRs, forwarding, classes of service, HTTP
  lookups and programs; Trace is the engine on simulated legs. The
  registrar's policy side (tenants by SIP domain, credentials, the
  location service), a built-in fail2ban, call detail records, and
  Calls and Phones pages in every UI.
- SIP and media: being built in goframework.io (design D13; its
  telephony.md); pbxd's SIP and WebRTC legs plug into the engine and the
  registrar when they land.

## Build

```sh
python3 ~/go/src/goframework.io/tools/app-workspace.py .   # once: go.work over the local goframework
./build.sh                                                 # bin/pbxd, bin/pbxctl, bin/pbx-tui, bin/pbx-gui
./build.sh web                                             # the web UI's page too (tsc, esbuild)
GOPROXY=off go test ./...
```

## Run

```sh
bin/pbxd &                                             # the user's folders; the machine's as root
bin/pbxctl tenants add --slug acme --name "Acme Inc."  # on pbxd's Unix socket: the machine's administrator
bin/pbxctl users add --login admin --role provider     # asks for the password
bin/pbxctl users add --login alice@acme --role admin
bin/pbxctl tenants assign --tenant acme --did +12125550100..199   # the numbers acme's admins may route
bin/pbxctl tenants assign --tenant acme --mac 805ec0123456        # and the desk phones shipped to it
```

DIDs and desk phones' MACs are the provider's to hand out (design D15):
a tenant's admins use only those assigned to it. What the provider loads
itself is assigned on the way.

pbxd's Unix socket only lets in pbxd's own user and root, who act as the
install's provider. For UIs on other machines, add a listener to
`pbxd.json` in pbxd's config folder (`~/.config/comms-pbx/` for a user):

```json
{
  "listen": ["unix:///run/user/1000/comms-pbx/pbxd.sock", "wss://0.0.0.0:7444/clients"],
  "tls": {"certificate": "/etc/comms-pbx/cert.pem", "key": "/etc/comms-pbx/key.pem"}
}
```

Load a whole office at once (objects may point at each other), check it,
and see what calls would do:

```sh
bin/pbxctl objects put --tenant acme < examples/office.json
bin/pbxctl check --tenant acme
bin/pbxctl trace --tenant acme --to +12125550100 --at 2026-12-25T10:00:00-05:00
bin/pbxctl trace --tenant acme --extension 202 --to 9011493012345
```

The web UI: give pbxd a WebSocket listener and a page listener in
`pbxd.json`, and open http://127.0.0.1:7480:

```json
{
  "listen": ["unix:///run/user/1000/comms-pbx/pbxd.sock", "ws://127.0.0.1:7444/clients"],
  "web": {"listen": "127.0.0.1:7480"}
}
```

(On a server: `"wss://0.0.0.0:7444/clients"`, `"web": {"listen": ":443",
"url": "https://pbx.example.com"}` and `"tls"`.)

Or in a window: `bin/pbx-gui`, the same flags as the TUI. Or in a terminal: `bin/pbx-tui` (on pbxd's machine), `bin/pbx-tui --daemon
wss://pbx.example.com:7444/clients` (elsewhere; it asks to sign in).

Clients on other machines sign in first:

```sh
export PBX_TOKEN=$(bin/pbxctl --daemon wss://pbx.example.com:7444/clients signin --login alice@acme)
bin/pbxctl --daemon wss://pbx.example.com:7444/clients users list --tenant acme
```
