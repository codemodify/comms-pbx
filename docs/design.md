# comms-pbx design

An IP PBX built in Go on the local goframework.io, to replace Asterisk and
FreePBX (and similar: FreeSWITCH + FusionPBX, 3CX, Yeastar). Background
and evidence: [research/pbx.md](research/pbx.md).

This file records what the design review decided, in the order it was
decided. Open items are at the end.

## Decided

### D1. Replace Asterisk and FreePBX

comms-pbx is both halves: the engine Asterisk is (SIP, media, call
control, programmability) and the product FreePBX is (the admin's object
model, phone provisioning, user portal, backups, operations). Someone
running either today must be able to move to comms-pbx and lose nothing
they rely on. The feature catalogue in research §4 is the scope; its
priorities set the order.

### D2. Own SIP and media stack; gaps logged

The SIP stack, SDP, RTP/RTCP/SRTP, STUN/ICE/TURN, DTLS/WebRTC, the audio
codecs and the audio processing are written in this project, not taken
from sipgo/diago/pion. Everything a framework could hold for any
application is logged in [../goframework-gaps.md](../goframework-gaps.md)
(#1–#7 today) and written here in a shape that can move into goframework.io
(`networking-sip`, `networking-rtp`, `codecs-audio-*`, ...) once the
framework takes it.

Superseded by D13: the framework took it, and builds it.

### D3. Three UIs, each for admins, operators and users

TUI, GUI and WUI each serve every role: admins (configure the system),
operators (receptionists, supervisors: live calls, queues, transfers) and
users (their calls, voicemail, forwarding, call history). What a person
sees depends on their role, not on which UI they open.

### D4. Call flow: a graph of typed nodes, two ways out, no scripting

- An admin builds call flow from typed nodes (inbound route, time
  condition, IVR, ring group, queue, voicemail, announcement, ...), each
  a form, each outcome pointing at another node (FreePBX's
  "destinations"). The UIs show and edit it as a graph.
- **HTTP lookup node**: calls a URL with the call's details and branches
  on the answer (CRM lookups, VIP routing, blocklists kept elsewhere).
- **Program node**: hands the call to an external program, which drives
  it through the call-control API (answer, play, record, collect digits,
  bridge, transfer, hang up) and returns it to the graph or ends it.
  Programs connect as goframework.io plugins or as API clients. This
  replaces Asterisk's AGI and ARI. It is the same API the UIs use for
  live call control, so it is built once.
- **No embedded scripting language** (no Lua/JS in the daemon).

### D5. A softphone in every UI

Users place and receive calls from the WUI, the GUI and the TUI:
- WUI: WebRTC in the browser (SIP over WSS, DTLS-SRTP, ICE, Opus):
  gaps #1–#5.
- GUI and TUI: the UI process is a SIP endpoint with the machine's
  microphone and speaker: gap #7 (audio device I/O), plus #1, #2, #5, #6.
  The TUI softphone matters for operators on a terminal and for testing.
- Desk phones and third-party softphones keep working alongside: a user's
  devices all ring.

### D6. Multi-tenant from day one

Every object (extensions, numbers, trunks, routes, nodes, prompts,
recordings, CDRs, users) belongs to a tenant. A single-company install is
one tenant and does not see the concept. A provider runs many tenants on
one install, with a provider-level admin above tenant admins (FusionPBX's
domains, Wazo's tenants). Tenants are kept apart in SIP (per-tenant
domains or prefixes), in storage and in the API.

### D7. Licence: The Free License

The same as comms-mail, comms-chat-team and commander
([../license](../license)). Code from copyleft projects (Asterisk and
FreePBX are GPL) is not reused, only their ideas; MIT/Apache/MPL code can
be used under its terms. Asterisk's core sound prompts (CC-BY-SA) are a
separate question, pinned in [../todo](../todo).

### D8. Contact centre: queues, agents, supervisors, reports

In the product:
1. **Queues**: strategies (ring-all, longest-idle, round-robin with
   memory, fewest-calls, random, linear), weights, music, position and
   estimated-wait announcements, periodic messages, max wait and exit
   keys to another destination, join/leave-when-empty rules, overflow,
   priority callers.
2. **Agents**: static and dynamic members, log in/out, pause with reason
   codes, wrap-up time.
3. **Supervisors**: listen, whisper, barge; a live wallboard (the TUI on
   a wall screen is one).
4. **Reports**: answered/abandoned, average wait and handle time, service
   level, per queue and per agent.

Skills-based routing, queue callback and an outbound dialer are pinned in
[../todo](../todo).

### D9. One daemon; UIs are API clients and SIP phones

```
             TUI / GUI / WUI (admin · operator · user views, by role)
               │ management, live state, call control      │ the UI's softphone
               │ goframework app protocol                  │ SIP (UDP/TCP/TLS) + RTP: TUI, GUI
               │ Unix socket locally, wss:// + token       │ SIP over WSS + WebRTC: WUI
               │ (the WUI's page: pbx-wui, which passes    │
               │  its WebSocket on to pbxd)                │
               ▼                                           ▼
 ┌──────────────────────────────── pbxd ────────────────────────────────┐
 │ pbxapi: management, call control, events (UIs, program nodes, plugins)│
 │ store: tenants, users, extensions, devices, trunks, routes, nodes,    │
 │        prompts, voicemail index, CDR/CEL, audit log; changes live     │
 │ call engine: legs, bridges, the node graph, queues, parking, features │
 │ SIP: transports, registrar, trunks, dialogs, B2BUA, NAT, bans, limits │
 │ media: RTP/SRTP, ICE/DTLS, codecs, jitter, DTMF, mix, play, record    │
 │ services: voicemail (+ e-mail), provisioning, backups, metrics       │
 └──────────────────────────────────┬───────────────────────────────────┘
                                    │ SIP + RTP
                 desk phones, third-party softphones, SIP trunks
```

- **One process**: signalling, media, call engine, store and API in one
  binary, installed as an OS service (`app-as-service`). The SIP layer and
  the media layer talk through an internal interface, so they can split
  into separate processes later.
- **The UIs never touch SIP for management.** They use `pbxapi` through
  goframework's app protocol (Go stubs for the TUI and GUI, TypeScript
  stubs for the WUI). The WUI is its own program, `pbx-wui`, as for every
  app of the suite (the owner, 2026-11-09; ledger R30): it serves the
  page and passes the page's WebSocket on to pbxd (until 2026-11-10 pbxd
  served the page on a second listener).
- **A UI's softphone is a SIP device of the signed-in user.** It gets its
  SIP credentials through `pbxapi` and registers like a desk phone, so
  the call engine treats all of a user's devices the same way.
- **Program nodes and plugins use `pbxapi`** too (D4).

### D10. Code layout: framework-shaped packages kept apart

Everything D2 has us write that goframework.io could hold lives in its own
package under `pkg/`, named the way it would be in the framework.
Packages in `pkg/` import only the standard library, goframework.io and
each other, never `internal/` or `pbxapi`. That way each moves over with
an import-path change:

| Package (`pkg/...`) | Holds | Gap |
| --- | --- | --- |
| `sip` | parser, builder, transactions, dialogs, transports, digest, DNS SRV | #1 |
| `sdp` | offer/answer | #1 |
| `rtp` | RTP/RTCP sessions, RFC 4733, SRTP (SDES) | #2 |
| `stun`, `ice` | STUN client/server, ICE-lite then full ICE, TURN client | #3 |
| `dtls` | DTLS 1.2 with use_srtp | #4 |
| `codecs/g711`, `/g722`, `/opus` | frame codecs | #5 |
| `audio` | PCM frames, resample, mix, jitter buffer, tones, Goertzel, WAV | #6 |
| `audiodev` | microphone/speaker per OS | #7 |
| `smtp`, `schedule` | e-mail submission; RRULE schedules and ICS holidays | #10 |

The PBX itself, one Go module (office-calculator's layout) built with a
`go.work` over the local goframework.io:
- `pbxapi/`: the API as Go interfaces, with generated Go and TypeScript
  stubs;
- `daemon/` → `pbxd`; `ctl/` → `pbxctl` (the API from a shell: bootstrap,
  scripts, tests); `tui/` → `pbx-tui`; `gui/` → `pbx-gui`; and the WUI's
  page in `wui/web/`, built into `internal/wui/frontend`, which `wui/`
  → `pbx-wui` embeds and serves (D9);
- `internal/...`: store, auth, engine, nodes, registrar, trunks, media
  server, voicemail, cdr, provisioning.

**Exception to D2:** the database engine. Writing our own SQLite is out
of scope: the store uses goframework.io's data-sql (gap #8, fixed) with
`modernc.org/sqlite` (pure Go) as its driver, which data-sql leaves to the
program.

### D11. Codec order

Writing Opus from scratch is the largest single piece of D2 (SILK + CELT,
encoder and decoder). Browsers' WebRTC also negotiates G.711, so the
order is **G.711 → G.722 → Opus**. The WUI phone ships on G.711 first and
gains Opus when it is ready.

### D12. Build plan

Each milestone builds, passes its tests and runs before the next starts.
A SIP test harness (scripted UAs that place, answer, transfer and check
audio, SIPp-style) grows with every milestone and runs in CI.

1. **Foundations**: repo layout, `go.work`, pbxd on `app-as-service`,
   store with migrations and tenants, sign-in and roles, `pbxapi` on
   clienthost (Unix socket, wss), an admin command to bootstrap the first
   tenant and admin.
2. **SIP core**: parser (fuzzed from the first day), transactions,
   UDP/TCP/TLS transports, digest auth, registrar with device status
   (qualify), bans and rate limits.
3. **Media core**: RTP/RTCP, G.711, RFC 4733 DTMF, jitter buffer, WAV
   playback and recording, tones.
4. **First calls**: B2BUA extension-to-extension calls, hold with music,
   blind and attended transfer (REFER/Replaces), forward/DND/call
   waiting, NAT handling, CDR/CEL. *Desk phones can call each other.*
5. **The outside world and call flow**: trunks (registration and IP),
   numbers, inbound and outbound routes, emergency route, class of
   service; nodes: extension, ring group, IVR, time condition (own
   schedules), announcement, voicemail (with e-mail and MWI), HTTP lookup
   node, program node and the call-control API. *A usable office PBX.*
6. **TUI**: admin, operator live panel, user view, softphone without
   audio devices first (for tests), then with `audiodev`.
7. **WUI**: admin/operator/user views, graph editor; WebRTC phone (WSS,
   ICE-lite, DTLS-SRTP, G.711).
8. **GUI**: the same views on desktop-ui; softphone on `audiodev`.
9. **Breadth**: queues, agents, supervisors, wallboard and reports (D8);
   conferences, park/pickup, paging/intercom, BLF/presence, SRTP, G.722,
   Opus, SIP trace view in all three UIs, backups.
10. Pinned items, as each is decided.

### D13. SIP and media built in goframework.io, not here (2026-11-03)

D2 had comms-pbx write the SIP and media stack "in a shape that can move
into goframework.io once the framework takes it". The framework took it
the same night: goframework.io's todo.md (2026-11-03 ~02:50 and ~03:10)
accepts gaps #1–#10 as in-house modules (`networking-sip`, `-sdp`,
`-rtp` with SRTP, `-stun`, `-turn`, `-ice`, `-dtls`, `-webrtc`,
`-smtp`; `codecs-audio-*`; `audio-dsp`; `system-audio-*`; `data-sql`;
`auth-*`; schedules in `xtend-time`), with a telephony and audio design
note first and the building in waves after it. Writing the same stack
here in parallel would duplicate that work and fork its API.

Decided: comms-pbx builds on those modules as they land and does not
write its own; until then it builds everything above SIP, which needs
none of it. The build plan's order changes accordingly (D12):
- done ahead of milestones 2–4: the configuration half of milestone 5:
  the object model (`pbxapi.Config`: extensions, devices, trunks, DIDs,
  inbound and outbound routes, classes of service, ring groups, IVRs,
  schedules, time conditions, announcements, voicemail boxes, prompts,
  HTTP lookups, program nodes), its rules (`internal/model`), the
  whole-graph check and the call tracer;
- next: the TUI (milestone 6) on what exists, then the WUI's and the
  GUI's admin and user views;
- milestones 2–4 (SIP core, media core, first calls) start when
  goframework.io's modules do, comms-pbx being their first user, its
  needs written down for the telephony design note (goframework-gaps.md
  #1–#7).

### D14. The call engine drives channels; Trace is the engine on simulated ones (2026-11-03)

goframework.io's telephony.md (designed the same night) leaves to pbxd
"which legs, and what to relay", "the ring group's strategy and hunt
steps", "what a transfer does to the call": the call engine. It is
written now, apart from SIP:
- `internal/engine` runs a call through D4's graph against interfaces:
  a `Channel` (a call leg: answer, play, collect digits, hang up), a
  `Dialer` (ring devices, dial out through trunks; the first to answer
  wins), a bridge, a clock, an observer (each step), and the HTTP lookup,
  program and voicemail nodes' services.
- SIP and WebRTC legs become `Channel`s, and the registrar's bindings the
  `Dialer`'s targets, once goframework's modules land; nothing above the
  interfaces changes.
- **Trace is the engine** with simulated channels, dialer and clock:
  what a trace says is what a call does, by construction. The same steps
  observed on real calls become the call event log (CEL).

### D15. Providers assign DIDs and MACs to tenants (2026-11-03)

A DID and a desk phone's MAC are install-wide: before D15 whichever
tenant added one first had it, so a tenant could take another's number
before it did. Now a provider assigns them (`pbxapi.Tenants.Assign`,
`Unassign`, `Assignments`; pbxctl's `tenants assign`, every UI's Tenants
page), and a tenant's DIDs and devices take only what was assigned to it:
- a DID's number, or a device's MAC, not assigned to the tenant is
  `ErrForbidden`, whether free or another tenant's (which stays unsaid);
- a provider's own put assigns a free number or MAC on the way (the
  machine's administrator loading an office), never another tenant's;
- a number or MAC is taken back only once no DID or device of the
  tenant's has it (`ErrInUse`); a tenant deleted gives its back;
- DIDs come in blocks: `+12125550100..199` assigns 100 numbers, up to
  10,000 at once;
- an install upgraded keeps what its tenants hold: the migration assigns
  each the DIDs and MACs it has.

## Open

- ~~DIDs and phones' MACs across tenants~~: decided, D15.
- ~~Concurrent edits~~: done the same night: a put naming an `updated`
  older than the object's is refused with `ErrConflict` (the UIs' editors
  and self-service send it; imports, without it, are not checked).

## Pinned

Research §9 Q8–Q14 (provisioning, regions, prompts, AI, comms-chat-team
integration, fax/video, HA) and D8's advanced contact-centre features are
pinned in [../todo](../todo), each with the proposal made in the review.

## Progress (2026-11-07)

Against D12's build plan:

| Step | State |
| --- | --- |
| 1. Foundations | done: pbxd, store (SQLite, migrations), tenants, users, four roles, sessions, audit log, pbxapi over goframework's protocol, pbxctl |
| 2. SIP core | done on goframework.io's networking-sip (D13; internal/sipserver): registration to the tenant's domain over UDP, TCP, TLS and WebSocket, digest (SHA-256 and MD5, or one per device), each binding with its flow and dropped with its connection, qualify by OPTIONS each minute, bans and per-source rates in the guard; tested on siptest's network and live over UDP and TCP (TLS and WSS listeners configured, not yet tried against a phone) |
| 3. Media core | mostly done (internal/media, 2026-11-09): a leg's RTP session on networking-rtp from pbxd's range, its offer and answer by networking-sdp, G.711 relayed between legs without decoding, RFC 4733 digits received and sent, WAV prompts (codecs-container-wav, audio-dsp's resample, codecs-audio-g711) paced by one rtp.Clock, recordings into WAV, tones by audio-dsp; not yet: a jitter buffer and in-band DTMF (nothing decodes a stream to listen to yet but recording), SRTP |
| 4. First calls | done (internal/sipserver's calls.go and transfer.go, 2026-11-09): calls from registered phones through the engine (D14), every phone of an extension rung at once (networking-sip's Fork), 180 relayed, CANCEL and BYE followed both ways, media bridged, re-INVITEs answered from the leg's media, hold with music, blind transfer (the transferee sent on through the engine as the transferor dials, a call record of its own) and attended transfer (REFER with Replaces: the consultation's party taken from its bridge), voicemail recorded, busy told 486, a call record each; tested on siptest's network and live (IVR, digits, audio both ways, a blind transfer). Call waiting has no limit yet (every call rings); NAT is symmetric RTP's latching and requests over the phone's flow |
| 5. Outside world and call flow | most of it (2026-11-09): the configuration (every object kind, Check, Trace); trunks registering (networking-sip's Register) and taking calls by address, calls in to DIDs through the inbound routes and out through the outbound routes with the class of service and emergency caller ID, HTTP lookups on real calls; voicemail recorded, e-mailed (networking-smtp's queue, codecs-text-email), message-waiting by SUBSCRIBE (RFC 3842), heard by dialling *97 (internal/mailbox). Tested on siptest's network (a provider phone, a second pbxd registering) and live (a trunk registered to a second pbxd, a call out authenticated by it). Program nodes (2026-11-09): pbxapi.Control, programs connecting as clients (Serve, then OfferedEvent per call, Answer, Play, Collect, Transfer, Return, Hangup; EndedEvent), examples/program; tested with a program client and live (an IVR option to a program that transfers). The UIs' Voicemail pages (pbxapi.Calls' Messages, Recording, Heard, DeleteMessage; played in the web UI) and Trunks pages (2026-11-09). Not yet: trunks' MaxCalls and DTMF modes, live call control from the UIs on the same API |
| 6. TUI | done, without the softphone (needs SIP, RTP, system-audio) |
| 7. WUI | done, without the browser phone (needs WebRTC) |
| 8. GUI | done, without the softphone |
| 9. Breadth | call records (CDR/CEL) done; the rest waits for calls |

Nothing waits for the owner: P13 and P14 became D13 and D14, and the DIDs
and MACs question D15 (2026-11-03).
