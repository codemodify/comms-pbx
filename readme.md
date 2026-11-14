# comms-pbx

An IP PBX in Go, to replace Asterisk and FreePBX: one daemon (`pbxd`) and
three UIs (terminal, desktop, web) for admins, operators and users, built
on the local [goframework.io](https://goframework.io).

- What a PBX is and does: [docs/research/pbx.md](docs/research/pbx.md)
- What was decided, and the build plan: [docs/design.md](docs/design.md)
- What goframework.io lacks for it: goframework's one ledger of app requests (`goframework.io/app-requests.md`)
- Pinned for later: [todo](todo)
- Picking the work up: [handover.md](handover.md)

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
- The web UI, `pbx-wui`: the same pages as the terminal UI, in a
  browser (plain TypeScript on goframework's TypeScript client, its stubs
  generated from pbxapi; a strict Content-Security-Policy). pbx-wui serves
  the page and passes its WebSocket on to pbxd; its own launch-link
  sign-in is off by default (`--sign-in` or `"signIn": true` turns it on).
- The desktop UI, `pbx-gui`, on goframework's desktop-ui: the same pages
  in a window (Wayland, X11, Windows, macOS); `--headless` paints it into
  a PNG.
- The call engine (design D14): the call flow run against call legs,
  ring group strategies, IVRs, forwarding, classes of service, HTTP
  lookups and programs; Trace is the engine on simulated legs. Call
  detail records, and Calls and Phones pages in every UI.
- Milestone 2, SIP core, on goframework.io's networking-sip (design
  D13): phones register over UDP, TCP, TLS or WebSocket to their
  tenant's domain (`acme.<sip.domain>`), proving their device's secret by
  digest (SHA-256 and MD5, or one alone per device: `"digest": "md5"`);
  pbxd reaches each over the connection it registered on and asks it
  with OPTIONS each minute whether it is there (the Phones pages'
  "Answers"). Sources failing digest 10 times in 10 minutes are banned
  (`pbxctl bans`, `pbxctl unban`), and every source is held to 20
  messages a second.
- Milestones 3 and 4, the first part: phones call each other. A call
  from a registered phone goes through the call engine: extensions ring
  on every phone registered (ringing relayed to the caller), the audio
  and keypad digits (RFC 4733) relayed between the two legs over
  networking-rtp without decoding (G.711), IVRs and announcements play
  their prompts (WAV files in the data folder's `prompts/`, resampled to
  8 kHz) and gather digits, voicemail records the caller into the data
  folder's `voicemail/`, hold with music (the prompts folder's
  `hold.wav`, else a beep every ten seconds), blind and attended
  transfer from the phones (REFER, with Replaces), forwarding and do not
  disturb as configured, busy callers told so (486), and each call
  recorded (Calls pages).
- Milestone 5, most of it: trunks register with their providers
  (`pbxctl trunks`), calls come in from them to the tenant's DIDs through
  the inbound routes and go out through the outbound routes (in the
  trunk's number format, with the extension's outbound or emergency
  caller ID); voicemail e-mails its owner (with the recording when the
  box says so, through goframework's SMTP queue), lights the phones'
  message-waiting lamps (SUBSCRIBE message-summary), and plays an
  extension's messages when it dials `*97` (7 deletes, 4 plays again).
  Program nodes hand calls to programs connected through `pbxapi.Control`
  (answer, play, collect, transfer, return, hang up; replacing AGI and
  ARI): see [examples/program](examples/program/main.go). Every UI has
  a Voicemail page (staff see the tenant's boxes, users their own; the
  web UI plays the messages, all mark them heard and delete them) and a
  Trunks page for staff. Not yet: playing voicemail in the terminal and
  desktop UIs (with their softphones), browser calls (WebRTC), G.722 and
  Opus, SRTP.

## Build

```sh
python3 ~/go/src/goframework.io/tools/app-workspace.py .   # once: go.work over the local goframework
./build.sh                                                 # bin/pbxd, bin/pbxctl, bin/pbx-tui, bin/pbx-gui, bin/pbx-wui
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
`pbxd.json` in pbxd's config folder (`~/.config/comms-pbx/` for a user,
on every system):

```json
{
  "listen": ["unix:///run/user/1000/comms-pbx/pbxd.sock", "wss://0.0.0.0:7444/clients"],
  "tls": {"certificate": "/etc/comms-pbx/cert.pem", "key": "/etc/comms-pbx/key.pem"}
}
```

Phones register to `<tenant>.<domain>` on pbxd's SIP listeners
(`udp://:5060` and `tcp://:5060` unless `pbxd.json` says otherwise), with
their device's username and secret (`pbxctl objects list --kind device
--json`). A one-company install names its tenant `defaultTenant`, and
its phones register to the PBX's address:

```json
{
  "sip": {"domain": "pbx.example.com", "defaultTenant": "acme",
          "listen": ["udp://:5060", "tcp://:5060", "tls://:5061"],
          "advertise": {"udp://:5060": "203.0.113.5:5060"},
          "allow": ["198.51.100.0/24"]}
}
```

(`advertise` is the address a NAT in front shows; `allow` the networks
never banned or limited, such as the office's or the carrier's.)

Calls' audio uses UDP ports 10000 to 20000 on the address phones reached
SIP at; behind a NAT, give its public address:

```json
{"media": {"address": "203.0.113.5", "firstPort": 10000, "lastPort": 20000}}
```

Voicemail's e-mail goes through a submission server:

```json
{"mail": {"server": "smtp.example.com:587", "username": "pbx@example.com", "password": "...", "from": "PBX <pbx@example.com>"}}
```

A prompt plays the WAV file its `file` names, relative to the data
folder's `prompts/` (`~/.data/comms-pbx/prompts/` for a user):
until one is given, a prompt is a second of silence (there is no
text-to-speech).

```sh
bin/pbxctl registrations --tenant acme   # where each device is, and whether it answers
```

Load a whole office at once (objects may point at each other), check it,
and see what calls would do:

```sh
bin/pbxctl objects put --tenant acme < examples/office.json
bin/pbxctl check --tenant acme
bin/pbxctl trace --tenant acme --to +12125550100 --at 2026-12-25T10:00:00-05:00
bin/pbxctl trace --tenant acme --extension 202 --to 9011493012345
```

The web UI: give pbxd a WebSocket listener, and the web UI's address in
its `"wui"`, in `pbxd.json`; run `bin/pbx-wui` beside it, and open
http://127.0.0.1:7480:

```json
{
  "listen": ["unix:///run/user/1000/comms-pbx/pbxd.sock", "ws://127.0.0.1:7444/clients"],
  "wui": {"listen": "127.0.0.1:7480"}
}
```

pbx-wui serves the page at `127.0.0.1:7480` and passes its WebSocket
(`/clients`, beside the page) on to `ws://127.0.0.1:7444/clients`, by
default; `pbx-wui.json` in the same config folder changes them
(`listen`, `daemon`, `hosts`, `tls`). It answers only to its own names
(421 to any other: a site whose name was pointed at the server) and
passes on only its own page's WebSocket (403); pbxd checks the page's
origin again, against `origins` and those of its `"wui"`'s `listen` and
`hosts`, so the names go in both files. pbx-wui tells pbxd each browser's
address (the Forwarded header), which pbxd takes from the loopback
interface when `"wui"` is set, so sign-ins are throttled by address as
well as by login; pbxd.json's `"proxies"` names others (pbx-wui on
another machine, a proxy ending TLS in front of pbxd), `[]` none. On a
server: pbx-wui.json
`{"listen": ":443", "hosts": ["pbx.example.com"], "tls": {"certificate":
"…", "key": "…"}}`, and the same `listen` and `hosts` in pbxd.json's
`"wui"`. pbxd no longer serves the page: its `"web"` is refused, saying
what replaces it.

pbx-wui's own sign-in, a launch link, is **off by default** (the owner,
2026-11-14): whoever reaches the page gets pbxd's sign-in form, as the
terminal and desktop UIs do, and `bin/pbx-wui open` opens
`http://127.0.0.1:7480/` (`link` prints it). The checks above (its own
names, its own page's connection) stay on either way. Turn it on where
pbxd's sign-in form should not be reachable at all by the machine's other
accounts, or by people on the network, without a link from you:
`"signIn": true` in `pbx-wui.json` (`PBX_WUI_SIGNIN=true`), or
`bin/pbx-wui --sign-in`. The page is then for the person given its link:
pbx-wui prints one when started on a terminal, `bin/pbx-wui link` prints
a new one and `bin/pbx-wui open` opens one (give them `--sign-in` too
when the setting is not in the file; on a server, put one of `hosts` in
place of 127.0.0.1). A link is good once, for ten minutes; the browser
exchanges it for a session cookie (`pbx-wui-<port>`, HttpOnly,
SameSite=Strict, Secure over TLS), which ends after 12 hours unused, 7
days at most, or at the page's **End session** (shown only with sign-in
on; pbxd's own **Sign out** is beside it, as before). The page then says
"Session ended", naming `pbx-wui open`. The links are signed with
`pbx-wui.key` in comms-pbx's runtime folder (only its user may read it).

Or in a window: `bin/pbx-gui`, the same flags as the TUI. Or in a terminal: `bin/pbx-tui` (on pbxd's machine), `bin/pbx-tui --daemon
wss://pbx.example.com:7444/clients` (elsewhere; it asks to sign in).

Clients on other machines sign in first:

```sh
export PBX_TOKEN=$(bin/pbxctl --daemon wss://pbx.example.com:7444/clients signin --login alice@acme)
bin/pbxctl --daemon wss://pbx.example.com:7444/clients users list --tenant acme
```
