# Handover: comms-pbx (as of 2026-11-20: the gate covers all three UIs, nothing uncommitted)

For whoever picks this up next, a Claude session or a person: what this
is, the rules the owner set, how to build and check it, where it
stands, and what comes next. Read this first, then
[docs/design.md](docs/design.md) (the decisions D1–D15 and the
progress table) and [goframework-gaps.md](goframework-gaps.md).

> **Since 2026-11-09 goframework-gaps.md is retired** (its last version is at
> a5d9d22; a "goframework-gaps.md #N" in the code or the docs means that file).
> What comms-pbx needs from the framework, and what it still has to adopt,
> is in the framework's one ledger, `/home/user/go/src/goframework.io/app-requests.md`.
> New needs go by message to the framework session, with a row added
> there (../CLAUDE.md, "The loop"). Read every "log a gap in
> goframework-gaps.md" below that way.

## What it is

An IP PBX in Go to replace Asterisk and FreePBX: one daemon (`pbxd`)
and three UIs (terminal `pbx-tui`, desktop `pbx-gui`, web `pbx-wui`,
which serves the page and passes its WebSocket on to pbxd), plus
`pbxctl` for scripts. Multi-tenant: a provider runs it, and
tenants (companies) have admins, operators and users. It is built on
the local goframework.io workspace at `~/go/src/goframework.io` (last
checked 2026-11-11, workspace at 814be11, app-spec 491a057, app-plugin
154efcc, app-client-typescript fed14c0).

## The owner's rules (follow them)

1. **No AI attribution, ever.** No `Co-Authored-By: Claude…` trailer,
   no "Generated with Claude Code" line, in commits, PRs or tags.
   Commits are the owner's alone. This is in `~/.claude/CLAUDE.md` and
   overrides any tool default that asks for attribution.
2. **Use goframework.io to the maximum.** Before writing infrastructure
   (SIP, RTP, codecs, audio, auth, mail, schedules, storage, UI widgets),
   look in `~/go/src/goframework.io` (todo.md, go.work, the module
   folders and their readmes). If the framework has it, use it. If it is
   planned, wait for it and work on app-level parts meanwhile. If it is
   missing, log a gap in `goframework-gaps.md` rather than writing a
   local copy. (The owner said: "we need to leverage the goframework to
   max, if need to wait for it to finish its stuff then wait".)
3. **Work on the `dev` branch; commit, don't push.** The owner pushes.
   Commit messages are prose: a subject line, then what changed and why.
4. **"Check for framework changes"** means: `git log` in
   `~/go/src/goframework.io` since the commit named in
   goframework-gaps.md, look at the module repos (each module folder is
   its own git repo), read the entries addressed to comms-pbx in the
   framework's `todo.md`, update goframework-gaps.md, then build and
   test comms-pbx against the new framework.

## Build, test, run

```sh
python3 ~/go/src/goframework.io/tools/app-workspace.py .   # writes go.work (not committed)
GOPROXY=off go vet ./...
GOPROXY=off go test -race ./...      # all packages; service takes ~45 s, the rest seconds
./build.sh                           # bin/pbxd, pbxctl, pbx-tui, pbx-gui, pbx-wui
./build.sh web                       # rebuilds the web UI into internal/wui/frontend first (tsc and esbuild are local: offline)
cd pbxapi && GOPROXY=off go generate ./...   # after changing pbxapi: Go and TypeScript stubs
```

- Framework modules come in only through go.work, never go.mod. Always
  build with `GOPROXY=off`. Do not run `go mod tidy`: it rewrites go.mod
  wrongly for this workspace setup.
- After changing `wui/web/src/main.ts`, run `wui/web/build.sh` and
  commit the rebuilt `internal/wui/frontend/app.js` too.
- After changing `pbxapi`, bump `pbxapi.Version` (now 0.7.0) and
  regenerate the stubs, which also rewrites `wui/web/src/pbxapi.ts`.
- On the host, run go only as the suite's CLAUDE.md says: through
  goframework.io's `tools/capped.sh`, under `env -i ... GOPROXY=off
  GOMEMLIMIT=2GiB GOFLAGS=-p=4 DBUS_SESSION_BUS_ADDRESS=unix:path=/nonexistent`
  (GOOS inside the env -i for vet on windows, darwin, freebsd). Never run
  `bin/pbxd` or a UI binary on the host unless the owner asks: daemons run
  inside go tests, in temporary folders. The live-run recipe below is for
  when the owner asks for one.

Running pbxd for a live check, in folders of its own (not the owner's
real ones):

```sh
R=/tmp/pbxtest; mkdir -p $R/home/.config/comms-pbx $R/rt
# UserPlaces (since 2026-11-13) follows HOME alone: ~/.config/comms-pbx, ~/.data/comms-pbx
export HOME=$R/home XDG_RUNTIME_DIR=$R/rt
cat > $R/home/.config/comms-pbx/pbxd.json <<'EOF'
{"listen": ["unix:///tmp/pbxtest/rt/comms-pbx/pbxd.sock", "ws://127.0.0.1:47444/clients"],
 "wui": {"listen": "127.0.0.1:47480"},
 "sip": {"listen": ["udp://127.0.0.1:45060", "tcp://127.0.0.1:45060"], "domain": "pbx.test"}}
EOF
cat > $R/home/.config/comms-pbx/pbx-wui.json <<'EOF'
{"listen": "127.0.0.1:47480", "daemon": "ws://127.0.0.1:47444/clients"}
EOF
bin/pbxd &
bin/pbx-wui &                        # the web UI at http://127.0.0.1:47480
bin/pbxctl tenants add --slug acme --name "Acme Inc."
bin/pbxctl objects put --tenant acme < examples/office.json
bin/pbxctl users add --login root --role provider        # for the web UI's sign-in
```

Phones register to `acme.pbx.test` at 127.0.0.1:45060 with a device's
username and secret (`pbxctl objects list --tenant acme --kind device
--json`). No real softphone is installed on the dev machine. Live calls
were made with throwaway Go programs using siptest's `NewPhoneOn(nil,
…)` (a real-network SIP phone) plus `internal/media` legs for audio,
placed in a `tmp-*/` folder inside the repo (so they can import
`internal/`), and deleted after. Stop pbxd and wait about 6 s before
restarting: it unregisters trunks on the way out, and a second pbxd
refuses to start while the first holds its lock.

## How the work has been checked (keep doing it)

- Every change ships with tests. SIP tests run on siptest's in-memory
  network (`internal/sipserver`); media tests over loopback UDP.
- **Mutation checks:** after tests pass, break the code deliberately
  (one rule at a time), confirm a test fails, and restore it. Several
  tests were rewritten because they passed with the feature switched off.
- **Live runs** with the real pbxd, and with the UIs: the TUI in tmux
  (`tmux new-session -d -s pbxtui …`; tabs move with ctrl+pagedown and
  ctrl+pageup), the web UI in headless Chromium driven over the DevTools
  protocol by a small Node script.

## Where the code is

| Path | What |
| --- | --- |
| `pbxapi/` | the API as Go interfaces (Auth, System, Tenants, Users, Audit, Config, Live, Calls, Control), generated stubs |
| `daemon/` | pbxd: config (pbxd.json), wiring of store, service, SIP server, media, mail, web UI |
| `ctl/`, `tui/`, `gui/`, `wui/web/` | pbxctl and the three UIs (all API clients; `internal/link` is their shared helpers) |
| `internal/service` | pbxapi's implementation: roles, audit, config, live state, calls and voicemail, call control (`control.go`), the per-call engine (`engine.go`) |
| `internal/store` | SQLite through goframework's data-sql, migrations |
| `internal/model` | object rules, Check, dial patterns, schedules |
| `internal/engine` | the call engine (D14): a call's walk through the graph; Trace is the engine on simulated legs |
| `internal/sipserver` | SIP on networking-sip: registration and digest (`server.go`), calls (`calls.go`), bridge, hold and transfers (`transfer.go`), trunks (`trunks.go`), voicemail and message-waiting (`voicemail.go`) |
| `internal/media` | RTP legs on networking-rtp and networking-sdp: relay, prompts, digits, recording, music on hold |
| `internal/registrar`, `guard`, `mailbox`, `cdr`, `lookup`, `auth`, `wui` | the directory and location service, bans and rate limits, voicemail files, call records, HTTP lookups, passwords, pbx-wui's server (the page, `/clients` passed on to pbxd) |
| `wui/` | `pbx-wui`'s main (pbx-wui.json); its page's sources in `wui/web/` |
| `examples/` | `office.json` (a test office), `program/` (a call-control program) |

## Where it stands (design D12's milestones)

1. Foundations: done.
2. SIP core: done (registration over UDP, TCP, TLS and WebSocket;
   digest; qualify; bans and rate limits). TLS and WSS listeners were
   never tried against a phone.
3. Media core: mostly done. Missing: jitter buffer, in-band DTMF, SRTP.
4. First calls: done (calls, hold with music, blind and attended
   transfer, voicemail, busy 486). Missing: a call-waiting limit.
5. Outside world and call flow: done but for small items (trunks,
   inbound and outbound routes, voicemail e-mail, message-waiting, *97,
   program nodes through `pbxapi.Control`, Voicemail and Trunks pages).
   Missing: trunks' MaxCalls and DTMF modes; live call control from the
   UIs.
6–8. TUI, WUI and GUI: the admin and user views are done; the
   softphones are not (next).
9. Breadth (queues, conferences, BLF, G.722 and Opus, …): call records
   only.

Not checked live: voicemail e-mail against a real SMTP server; pressing
7 to delete during *97 (siptest phones send no digits); calls in from a
real provider.

## Round of 2026-11-11: R13, R32, R19, R33/R34 (all committed)

- **R13, the newest-state channel (9525c54).** pbxd keeps app-spec's
  states for the UIs in place of `pbx.changed` then fetching again:
  `pbxapi.TenantsState`, `UsersState`, `ObjectsState`,
  `RegistrationsState`, `VoicemailState`, `CallsState`, each a
  `pbxapi.Versions` (tenant ID → version, "" the install's; versions
  start at pbxd's start time in microseconds). Each value is the
  client's own (`Client.SetState`, internal/service/states.go): set in
  `Service.Connected` (pbxd's ClientsConfig.Connected, so the snapshot
  holds it) and at each change the client may see (the rule pbx.changed
  had, `seen`), under one lock. A user's UsersState follows their own
  account alone. internal/link's `Changed(state, tenants)` (client.OnState
  for each state); the TUI and GUI refresh the page shown once per burst;
  the page takes `states: api.configStates(...)` (stub `-states
  Config=States`). `pbx.changed` is still published, deprecated, to
  clients that take it: no renderer does. **The owner (2026-11-12): it is
  removed at pbxapi 1.0.**
- **R32 (dff08e3).** The UIs' tokens.json through vfs-source-disk's
  `WriteFile` (atomic, synced, `vfs.Mode(0o600)`), its folder 0700.
- **R19 (d1bf703, c681aa2, 4aaa6fc, e8552f1).**
  - Fork.Hunt: each extension's phones hunted by their bindings' q (an
    INVITE to the address of record, the ring time shared among q
    groups); phones without q ring together as before; no 3xx followed
    (it would bypass the outbound routes).
  - Session.Stats: each leg's audio quality (`media.Quality`) kept as a
    "media" step of the call record once a bridge is over.
  - Translator.Rebase: a leg whose far end moves (a re-INVITE with a new
    remote address) has its relay rebased, so the other side hears one
    stream.
  - ICE: a trunk's `"ice": true` (pbxapi.Trunk.ICE) runs a full agent on
    its legs (internal/media/ice.go: OfferICE controlling, AnswerICE
    controlled), host candidates on the leg's address, or on the
    interfaces carrying it when it is a NAT's; `media.Settings.ICEAddresses`
    for tests. A far end answering without ICE gets plain RTP on the
    agent's default candidates, its own sockets (networking-ice's
    Agent.Direct, R76; `directTo`, again at each re-INVITE). No STUN/TURN
    servers, no ICE restart, no trickle. **Unverified:** against a real
    Asterisk, behind a NAT, or beyond loopback. DTLS/SRTP stay LAN-only
    (the owner's rule): untouched.
- **R33/R34 (52d7b4f).** No spelled GOFRAMEWORK_DESKTOP_UI_* names in
  comms-pbx; its one workaround (the ICE fallback) was tagged `R76`,
  gone since R76 was adopted (below).
- Tests added: service TestStatesReachOnlyThoseWhoMaySeeThem; link
  TestTokensAreKeptForTheirUserAlone, TestWhatMoved; sipserver
  TestPhonesHuntedByQ, TestTrunkCallsWithICE (and the quality check in
  TestCallAnswered); media TestQuality, TestMovedSourceRebased, TestICE,
  TestICEFallsBack. Mutations caught: telling every client every state,
  dropping the bindings' q, dropping Rebase, dropping the ICE fallback.
- Checked: vet on linux, windows, darwin, freebsd; `go test -race ./...`;
  goframework's footprint check. No live run, no browser check (not
  allowed on the host in this round).

## R76 adopted (2026-11-11)

- internal/media/ice.go: a far end that answers an ICE offer without ICE
  keeps the leg's agent: `directTo` calls networking-ice's
  `Agent.Direct(1, stream.Remote)` and `Direct(2, stream.RemoteRTCP)`, so
  RTP and RTCP go from the very sockets the offer named. The old
  `fallBack` (agent closed, a plain session bound again on the same
  ports, racing anyone for them) is gone; no `R76` tag left. A re-INVITE
  moving the far end calls Direct again; a hold's 0.0.0.0 leaves it.
- Checked: TestICEFallsBack (the selected pairs' local ports are the
  offered RTP and RTCP ports, the remote the plain leg's, a second of
  tone heard), TestTrunkCallsWithICE, `go test -race ./...`, vet on
  linux, windows, darwin, freebsd.

## The web UI as its own program (R30, R38; 2026-11-10, committed 10d7e5b, aea1e3d)

- `wui/` → `pbx-wui` serves the page from `internal/wui`, on
  networking-http-server's helpers: `Hosts(LoopbackNames(listen) +
  hosts)` (421), `SecurityHeaders(wui.Policy)` (PagePolicy plus
  `media-src 'self' blob:` for voicemail, as the module's readme says to
  add a directive), `Recover`, the page through `Page` behind `Gzip`
  (no-cache with a content ETag, 304 on revalidation), and `GET /clients`
  passed on to pbxd behind `Origins(OriginsOf(listen, hosts...))`, the
  page's Origin kept. pbx-wui.json: `listen` (127.0.0.1:7480), `daemon`
  (ws://127.0.0.1:7444/clients, one of pbxd's listeners), `hosts`, `tls`
  (served over https when given).
- pbxd's second listener (the page's) is gone, with its own CSP code,
  `/config.json` and `wui.Origins`. Its `"wui"` object (`listen`,
  `hosts`) adds `OriginsOf` of them to the clients' `origins`; it needs a
  ws:// or wss:// listener. An old `"web"` makes pbxd refuse to start,
  saying what replaces it.
- The page connects to `/clients` beside it (wss:// on https), no longer
  to the URL config.json gave. Its token is kept under that URL, so a
  browser signed in before signs in once more.
- **R47 (adopted):** pbx-wui's proxy sets the Forwarded header for each
  browser (networking-http-server's `Forward`, nobody trusted in front of
  pbx-wui); pbxd's clients take it from the loopback interface when
  `"wui"` is set (`clientProxies`; pbxd.json's `"proxies"` overrides, `[]`
  for none), so `Client.Address` is the browser's and SignIn throttles by
  address and by login again (the loopback-only interim is gone).
- Tests: internal/wui's TestOnlyItsOwnPage, TestThePage,
  TestThePageHasNoInlineScript, TestNamesThatAreNot,
  TestOnlyThePagesOriginReachesTheDaemon, TestTheDaemonChecksTheOriginToo,
  TestTheDaemonIsToldTheBrowsersAddress; daemon's
  TestTheOriginsAreTheWebUIs, TestTheWebUIIsTrusted; service's
  TestSignInsThroughTheWebUIAreThrottledByAddressAndLogin,
  TestSignInsOnTheLoopbackInterfaceAreThrottledByAddress. The
  headless-Chromium live check was not run in this session.

## Next steps (proposed to the owner, not yet started)

The owner, 2026-11-21: comms-pbx is a large project for the **next
release**; nothing more on it this release. Start the next one here:

- **First: the sign-out race (goframework R385).** A call whose answer
  ends the caller's own session (SignOut, apis.go:97; the same `go closeEnded` follows
  endSessionsBut (a password change, :160), tenants' Update and Delete
  (:253, :284) and users' Update and Delete (:383, :436), which can end
  the caller's own session too) runs
  `go closeEnded(...)`, which calls `client.Close()` (service.go:218) and
  can end the connection before the call's reply is written: the caller
  gets "the client is not connected to its application". Repro:
  `go test -race -c -o svc.test ./internal/service`, then 4 copies at
  once of `svc.test -test.run 'TestSessionsEnd$' -test.count 50 -test.cpu 1,4`:
  163 of 400 fail at service_test.go:265 (0 of 50 in one quiet process;
  once in the gate's race suite under load, 2026-11-21). Fix when R385
  lands (`clienthost.Client.CloseAfterReply`, or as the framework
  shapes it): close the caller's own connection after its reply, the
  others' at once; no app workaround kept.
- Then the owner's call on the milestones below.

0. Try the ICE trunk against a real Asterisk (ice_support=yes) and a
   plain phone beside it in a VM, when the owner wants it. (R76 adopted
   2026-11-11: `fallBack` and its rebinding gone, `directTo` on
   networking-ice's Agent.Direct.)
1. Softphones: the TUI's (milestone 6, audio through
   goframework's system-audio-* and audio-playback), the web UI's browser
   phone (milestone 7, networking-webrtc: ICE-lite, DTLS-SRTP, G.711),
   then the GUI's (milestone 8). This also lets the TUI and GUI play
   voicemail.
2. The rest of milestone 5: trunks' MaxCalls and DTMF modes; live call
   control from the UIs on `pbxapi.Control`.
3. Milestone 3's gaps: SRTP, a jitter buffer, in-band DTMF (audio-dsp
   has the parts).

Ask the owner before starting any of these; they say "go" to proceed.

## Known behaviours and gotchas

- A trunk is recognised by the source address of its requests. A phone
  at the same address as a trunk is told apart only by its username in
  From (`Server.isDevice`).
- IVRs with direct dial wait the menu's full timeout after one digit,
  since a longer extension number might follow.
- Prompts are WAV files under the data folder's `prompts/`; a prompt
  without a file plays a second of silence (there is no text-to-speech).
  Music on hold is `prompts/hold.wav`, else a beep every ten seconds.
- An empty voicemail message is judged by the clock, not by the samples
  received, because phones that send nothing in silence leave short
  files.
- The `todo` file lists items pinned for later decision (provisioning,
  regulation, recorded prompts, AI, fax and video, HA).

## R93 adopted, 2026-11-12 (goframework app-spec fcff154, app-plugin 0d0a3ed)
- pbxapi's nine stubs regenerated: each registers its interface's method table (protocol.RegisterMethods), checked by its *_stub_test.go; pbxd (stripped, linux/amd64) 20.65 -> 18.69 MB (-9.5%), no <ReflectMethod> in -dumpdep. After a change to pbxapi, `go generate ./pbxapi` as before.

## the folders, 2026-11-13 (suite-handover 6c, the owner's decision)
goframework's UserPlaces (vfs-source-disk 8ca9fc0) keeps a user's pbxd
in ~/.config/comms-pbx and ~/.data/comms-pbx (pbx.db, prompts/,
voicemail/, mail/, tokens.json) on every system; the runtime folder is
unchanged, the service's folders (ServicePlaces) too. The readme and the
live-check recipe above follow (HOME, not the XDG variables).
**Done 2026-11-13 (suite item 6d):** internal/link/link_test.go and
gui/gui_test.go isolate the tokens file by a temporary HOME (and
USERPROFILE), no longer by XDG_STATE_HOME, which UserPlaces stopped
reading; TestTokensAreKeptForTheirUserAlone looks for
<home>/.data/comms-pbx/tokens.json. Checked by reading every path they
write (tokens.json through UserPlaces, pbxd's database and socket in
os.MkdirTemp, desktop-ui's headless window) before running them;
`go test -race ./internal/link ./gui` passes, vet on linux, windows,
darwin, freebsd.

## 2026-11-13: goframework fonts (fonts.md 2.3), step A
- **WUI fonts (step A):** the web UI serves goframework's graphics-fonts/webfonts under /fonts/ (internal/wui/wui.go): each face of `webfonts.Default()` (GoFrameworkUI-* and GoFrameworkCode-*, Regular, Italic, Bold, Bold Italic; font/woff2, cached a year) and `/fonts/fonts.css`, the `webfonts.CSS("/fonts/", faces)` @font-face rules (no-cache). The page links it (`<link rel="stylesheet" href="fonts/fonts.css">`) and names "GoFramework UI" first in its UI stacks and "GoFramework Code" first in its monospaced ones (wui/web/index.html and app.css; the copy under the embedded frontend folder is the same file, as build.sh copies it: no bundle rebuilt). The page's CSP is unchanged (its own origin's fonts and styles are allowed). Test: internal/wui TestThePagesFonts.
- Checked: vet on linux, windows, darwin, freebsd (./...); `go test -race`, one package at a time, of every package the change reaches and the handover calls safe: all pass; no font-only failures.

## pbx-wui's launch link, opt-in, 2026-11-14 (the owner: sign-in off by default; goframework R112, R216)
- **pbx-wui now has the suite's launch-link sign-in, off by default.** Off: behaviour exactly as before (every request served; pbxd's own sign-in form; the proxy passes the browser's headers as before). `pbx-wui link` prints `http://127.0.0.1:7480/` (https with `tls`), `pbx-wui open` opens it (system-open's URI); no key made.
- **Turning it on:** `"signIn": true` in pbx-wui.json (`PBX_WUI_SIGNIN=true`), or `--sign-in` anywhere on the command line (`link`/`open` take it too). On: `httpserver.Launch` (networking-http-server 0ab4307's `Off: !SignIn`), cookie `pbx-wui-<port>` (Secure over TLS), `launch.Require` on the whole mux after Hosts/SecurityHeaders/Recover, `POST /logout` behind Origins, `GET /sign-in` → `{"on": bool}`, the proxy drops the browser's Cookie; links signed with `pbx-wui.key` in comms-pbx's runtime folder (transport.TokenFile; the service folders as root), printed at start on a terminal, `link` prints one, `open` opens one through `pbx-wui-open.html` (0600) in the runtime folder. pbxd's sign-in then comes after it, unchanged.
- **The page:** a second header button, **End session** (`#sign-out`, hidden until `/sign-in` says on), beside pbxd's own **Sign out** (`#signout`, the account's, unchanged): named apart so the two are not confused. A "Session ended" notice (`#session-ended`, naming `pbx-wui open`); on a lost WebSocket or an unreachable pbxd the page probes `/` and, with sign-in on, a 401/403/redirect ends the page (connection aborted through the client's `signal`). With sign-in off nothing ends it. `[hidden]` forced in app.css.
- **Source map gone** (as D8 did for the other WUIs): wui/web/build.sh bundles without `--sourcemap`, `internal/wui/frontend/app.js.map` removed from git and the embed, `internal/wui/sourcemap_test.go` guards it.
- **On a server** (listen :443 with hosts): the link names 127.0.0.1 (pageAddress); give the person the same link with one of `hosts` in its place. A link is good once, ten minutes; sessions live in pbx-wui's memory.
- **Tests:** internal/wui TestSignInOff (paths served without a cookie, /sign-in off, link plain, rebound name 421, another site's WebSocket 403, the browser's Cookie still reaching pbxd as before, logout harmless), TestSignInOn (every path 401 and pbxd unreached without a session, the link once, cookie name and flags, /sign-in on, pbxd sees no cookie, cross-site 403 for the WebSocket and logout, logout ends it), TestThePagesSession (the real page and bundle); wui TestSignInFlag, TestPageAddress, TestTheLinkCommandsBothWays (off: plain address, nothing made; on: a link a Launch with the key takes once, key 0600), TestTheOpenPage. The older wui tests run unchanged (sign-in off, as before). Checks: vet linux, windows, darwin, freebsd ok; `go test -race ./...` ok except internal/service TestSessionsEnd once under load (`SignOut: the client is not connected`; untouched code; passes -count=3 alone).
- **Not run:** a browser.

## No End session button in the web UI, 2026-11-14 (the owner)
- **The page has no button ending pbx-wui's launch session, in either mode** (the owner, 2026-11-14: no Sign out in any web UI). The "End session" button added with the opt-in launch link (ae4d006) and its click handler are gone from wui/web (index.html, src/main.ts); the bundle rebuilt with wui/web/build.sh (no sourcemap). With sign-in on, a session ends by Idle (12 h) and Lifetime (7 days), or a restart; the "Session ended" notice and its guarded detection stay (GET /sign-in, sessionEnded only with sign-in on). pbxd's own account **Sign out** (`#signout`) is untouched.
- **The server keeps `POST /logout`** (behind Origins, harmless, unlinked): signin_test still ends a session through it (403 from another site, 303 from the page's origin).
- Tests: internal/wui TestThePagesSession: no `#sign-out`/"End session" in index.html, no `"/logout"` in app.js, pbxd's Sign out kept, the notice, `/sign-in`, the guarded end. readme and doc comments updated.

## 2026-11-20: R211, R123, the first gate entry
- **R211 (the owner, 2026-11-20: every destructive question defaults to No):** GUI's Delete of an object and of a tenant take `widgets.DefaultButton(widgets.ResultNo)`; the TUI's Delete of a user, a tenant, an object and a voicemail message `DefaultButton(0)` (Cancel) (4dd5e3d); the page's three deletes ask in its own `#confirm` with Cancel focused (`confirmDelete`, 4afc134), in place of window.confirm.
- **R123 (af98ae1):** the page takes the API's values from pbxapi.ts (`stub -typescript -constants -values Kinds`): api.Kind*, Dest*, Role*… in place of string literals. Left by an earlier agent uncommitted on 2026-11-19, finished and committed.
- **The pre-try gate (cd1a987):** `python3 ~/go/src/goframework.io/tools/pretry.py comms-pbx`: the race suite, the build, and in desk pbxd, pbxctl and pbx-wui (a tenant, an extension, a provider signing in on the page, the delete question's default, no console error). PASS 2026-11-20. The GUI's and the TUI's steps came later the same day (below).
- **w11 (2026-11-20):** `e2e/smoke/w11.py` (smoke.json's "w11", so the gate's default runs it; `--steps w11` alone): pbxd on its socket (%TEMP%\comms-pbx) and ws://, pbxctl, pbx-gui as the local administrator (fits; Delete asks with No focused, Return and Escape keep the extension, the Tab-diff ring), pbx-tui in Windows Terminal (a picture), the page in Edge. PASS 2026-11-20.
- pbx-wui answers /favicon.ico with 204 (the page has no icon).
- Seen once under load in the gate's race suite: internal/sipserver TestRefusals "the guesser is not banned"; 5 of 5 alone. Found and fixed later the same day (below).

## 2026-11-20 (later): the gate's GUI and TUI, Alt+X, the TestRefusals race
- **The gate (64283c4)** now runs, after the page's steps: pbx-gui and pbx-tui on pbxd's socket (`--daemon unix://…/pbxd.sock`, given since the gate gives a GUI the session's XDG_RUNTIME_DIR, not the home's), as the local administrator (no sign-in on the socket), each with an extension of its own from pbxctl (Front desk 202, Back office 203). GUI: listed, first window within 1366x768 frame included (1200x732), Delete asks with **No** focused (the GUI's words are Confirm's No/Yes, unchanged), Return keeps, Tab then Return (Yes) deletes; the focus is checked by pixels as Tab moves it from No to Yes (gui-button-*.png): the window's default look draws a dotted rectangle, no accent ring, so commander's coloured-pixel `ring_on` does not apply here. TUI (terminal resized to 1280x720: at its first 804x536 the names are cut): listed, Delete asks with Cancel the default, Enter keeps, Tab Enter deletes, Alt+X quits.
- **e2e/smoke_test.go (new, TestSmoke):** the host part: pbxd, pbxctl, pbx-tui in a pseudo-terminal (Cancel and Delete drawn apart, Enter keeps, Tab Enter deletes, Alt+X quits), pbx-gui --headless. `go test ./e2e/` after every change.
- **pbx-tui's keys (479ca5d):** Ctrl+Q and Alt+X quit (the header always said Ctrl+Q; only terminal-ui's Ctrl+C did); Ctrl+C, Ctrl+L, Ctrl+Z unbound (the owner, 2026-11-18).
- **Scale:** PASS at 1x and at 1.75; the coordinator chose 1.75 (08138d1).
- **TestRefusals (00ca064):** a real race: digest's Authenticate answers the 401 first, and the server counted the failure after, so the guesser could hear its third 401 before the ban. The server now uses digest's Check, counts the failure, then answers. Old 7 failures in 1200 runs under load, new 0 in 1200; `-count=30` of the package beside a full `go test -race ./...`: ok.

## 2026-11-20 (later still): the chrome rules, Light/Dark in the TUI and the page
Agreed by the coordinator. **What the owner will see when trying it:**
- **pbx-gui** (6ee740f): Breeze light by default (was the framework's default look). A Settings gear in the title bar, before the caption buttons: Settings › Appearance lists every framework theme; a pick applies at once and is kept (~/.config/comms-pbx/pbx-gui-theme.json). The window's own title bar holds what the row above the tabs held (who is in, the tenant picker for providers, Sign out when signed in); that row is gone. No window-menu button. The status bar is gone: its "who · tenant" duplicated the title bar, "connected" said nothing, "connecting to"/"sign in to <address>" go (the sign-in card shows the address); "connection lost, connecting again…" now shows in a strip under the title bar while it lasts. The first window is 1200x700 (was 1200x760). In Breeze the question's buttons read Yes, No (the look's order), No still the default with Breeze's blue ring.
- **pbx-tui** (39caf14): Light by default (was the terminal's own colours); Settings on the top line (right) picks Light or Dark, kept in ~/.config/comms-pbx/pbx-tui-theme.json. (Alt+X and Ctrl+Q quit since 479ca5d.)
- **pbx-wui** (742b868): the page is light whatever the system's scheme (it followed prefers-color-scheme); a gear at the header's end opens Settings with Light and Dark, kept in the browser.
- **The gate** (3e0ed0e) checks all of it: no menu bar, status bar, window-menu button or problem strip; Settings in the title bar as tall as the caption's buttons and before them; Breeze chosen by default; Adwaita picked and kept across a restart; the default No's ring by its accent (773 coloured pixels round No, 0 round Yes at 1.75) and as Tab moves it; the page light under a dark scheme, Dark kept across a reload. PASS at 1.75 with tests and build.
- **The owner's answer on the keys (2026-11-20):** the GUI has no keys, so the TUI and the page have none of their own; a status line stays only for state; every action is a visible control (Tab and Enter or Space on it, the mouse); Alt+X and Ctrl+Q quit (the suite's TUI rule); Delete keeps its accent while Cancel or No is the default. Done in pbx-tui (see below). The page had none of its own (Enter on a focused row opens it, as the window's table). The theme list opens on the chosen row since R253 (desktop-ui-widgets c0102c2), checked by the gate.

## 2026-11-20 (evening): pbx-tui without keys of its own (the owner's answer)
- **Gone:** F2 Tenant, F5 Refresh, Ctrl+O Sign out, n/Insert New, Delete, u Used by, h Heard, p Password, a Numbers, the Ctrl+P command palette and the key-hints line.
- **In their place, buttons where the thing is** (the window's): the top line has Tenant (providers), Sign out (signed in) and Settings at its end; over the objects Used by, Delete, New (the window's order); over Users Password, Delete, New; over Tenants Numbers, Delete, New; over Voicemail Heard, Delete. Refresh has no button: the window has none, and pbxd's changes refresh the pages. The status line (who, the tenant, connected) stays: state.
- **Kept:** Ctrl+Q and Alt+X; the widgets' own (arrows, Enter on a row, Tab, terminal-ui Tabs' Ctrl+PgDn/PgUp, a dialog's Escape).
- **Checks:** e2e TestSmoke and the gate send F2, F5, Ctrl+O, n, Insert, Delete, u, Ctrl+P on the objects and see the screen unchanged, no key-hints line; the delete is asked by the Delete button (Shift+Tab twice from the objects, Enter; the focus comes back to it, Enter asks again); the page's Delete keeps its danger colour while Cancel is the default.
- **The accent (R359, R363, 2026-11-20):** the GUI's Yes is drawn in the look's accent while No is the default (desktop-ui-widgets 0a6a569, no code change); the TUI's Delete the same (terminal-ui-widgets 69f182c: `PrimaryButton(1)` beside `DefaultButton(0)` in the deletes of an object, a user, a tenant, a voicemail message; 900f4fc). Checked: e2e TestSmoke (Delete bold on the accent; fails without), the gate (Yes's accent pixels; No's ring by its own pixels, focused against after Tab, 684 against 0). pbx has no "Replace it?" question.
- **TestBlindTransfer (80e1bdc):** a REFER sent as soon as the phone answered could beat the engine's bridge and get 603; it now waits for the leg's first bridge (2 s at most). Before 2 failures in 2400 stressed runs, after 0.
- The w11 gate (Windows 11: pbx-gui, pbx-tui in Windows Terminal, the page in Edge) came from another agent (2a30553); the gate's default runs it.


## R179 (the suite's faces, the owner's approval 2026-11-21)
- comms-pbx has no goldens or screenshot comparisons (the e2e test writes pictures for the gate, compares none): nothing to re-record. `go test -race ./...` passes with the system's fonts and with GOFRAMEWORK_DESKTOP_UI_SYSTEM_FONTS=0 (the bundled faces alone).
- **A page race found by the gate (fixed):** the page's delete question (confirmDelete, wui/web/src/main.ts) resolved on the dialog's close event, which comes as a task of its own; a question asked again before it came was answered Cancel by the first one's close, and its Delete then did nothing (the gate's "the extension gone" timed out in pbx-gate9 and pbx-gate15). It now answers on its buttons and on Escape (the dialog's cancel) at once; the gate asks, cancels and asks again in one go and checks Delete still deletes.
- The gate's first R179 run failed under a host load of about 30: TestSessionsEnd (the sign-out race above, R385), and the VM's AT-SPI and w11's ssh timing out; not a font change.
