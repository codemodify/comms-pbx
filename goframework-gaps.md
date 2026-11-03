# goframework.io gaps found building comms-pbx

Gaps and rough edges in goframework.io hit while building this IP PBX
(daemon, terminal UI, desktop UI, web UI), for the framework's
maintainers. Each entry says where it was verified and what would fix it.
New findings are appended under **Open** as they turn up; numbers are
never reused, so a number always means the same gap.

comms-pbx builds against the local goframework.io workspace at
`~/go/src/goframework.io`, last checked at **bb17675** (2026-11-03).

Entries #1–#10 were found during research
([docs/research/pbx.md](docs/research/pbx.md)), before any code: each is
something a PBX needs and a framework could hold for any application,
checked against the workspace's module list, readmes, todo.md and a
search of its sources. They will be re-checked against code once
comms-pbx uses the modules around them, and some may be withdrawn if the
design review keeps the feature out of scope.

## Where the framework stands (2026-11-03, 04:30)

Read from goframework.io's todo.md, telephony.md, media.md and auth.md
at 6855516:
- #1–#7: accepted the same night, to be built in-house as
  `networking-sip`, `-sdp`, `-rtp`, `-stun`, `-turn`, `-ice`, `-dtls`,
  `-webrtc`, `codecs-audio-*`, `audio-dsp`, `system-audio-*`;
  **designed** in telephony.md and media.md (every point of "What pbxd
  needs" below mapped, the policy left to pbxd), nothing built yet.
  Wave 1 is pbxd's first calls: the SIP core, SDP, RTP, G.711, audio-dsp.
- #8: fixed by `data-sql`, adopted (see Fixed).
- #9: the `auth-*` family designed in auth.md.
- #10: SMTP and schedules: dispatched (SMTP after checking comms-mail's
  port), not designed yet.
- #11: added to the app-spec agent's queue.
- #12: filed 03:56, not answered yet.

## Open

### 1. No SIP stack

Nothing parses or speaks SIP (RFC 3261) or SDP (RFC 8866): no message
parser, transactions, dialogs, transports, digest authentication. A
search of the sources for `sip`/`sdp` finds nothing outside the old
modules.

comms-pbx is a SIP registrar and B2BUA for desk phones, softphones and
trunk providers. Any VoIP application (PBX, softphone, SIP trunk tester,
door-phone, call recorder) needs the same layer; in Go it is
`emiago/sipgo` today.

Would fix it: `networking-sip`: message parsing and building (fuzzed),
client and server transactions, dialogs, UDP/TCP/TLS/WebSocket transports
on networking-connections (RFC 7118 for WSS), digest auth with MD5 and
SHA-256 (RFC 8760), `rport` (RFC 3581), DNS SRV/NAPTR resolution
(RFC 3263) through networking-dns; and `networking-sdp` for offer/answer
(RFC 3264).

### 2. No RTP/RTCP or SRTP

No module sends, receives or secures real-time media (RFC 3550, RFC 3711).
networking-connections' datagrams batch under a size; nothing keeps
sequence numbers, timestamps, SSRCs, RTCP reports, or SRTP keys (SDES,
RFC 4568).

Would fix it: `networking-rtp` (sessions, RTCP sender/receiver reports,
RFC 4733 telephone-events, symmetric RTP for NAT) and SRTP in it or beside
it, allocation-free in the packet path.

### 3. No NAT traversal: STUN, TURN, ICE

Nothing implements STUN (RFC 8489), TURN (RFC 8656) or ICE (RFC 8445).
comms-pbx needs them for browser calls from the web UI and to learn its
own public address behind NAT; any peer-to-peer application (file
transfer, screen sharing like lan-screen-control) needs them too.

Would fix it: `networking-stun` (client and server), `networking-turn`
(client; server optional), `networking-ice` (full and lite agents).

### 4. No DTLS, so no WebRTC media

Go's standard library has no DTLS, and goframework.io adds none. WebRTC
requires DTLS-SRTP (RFC 5764) for media keys. Without it the WUI's
browser softphone cannot exist on goframework.io alone; `pion/dtls` and
`pion/webrtc` are the third-party way.

Would fix it: `networking-dtls` (1.2 at least, with the SRTP extension),
then a WebRTC peer connection on #2, #3 and it.

### 5. No real-time audio codecs

todo.md plans `codecs-media-audio-*` (mp3, vorbis, opus...) "later", as
decoders for files. A phone system needs encoders and decoders that work
on 20 ms frames in real time: G.711 µ-law/A-law (ITU-T G.711), G.722
(wideband desk phones), Opus (RFC 6716, WebRTC's codec, with in-band FEC
and DTX). Today that means `pion/opus` (decoder) or `thesyncim/gopus`.

Would fix it: `codecs-audio-g711`, `-g722`, `-opus` with a frame-based
encode/decode contract shared with the file decoders, allocation-free per
frame, and test vectors (RFC 8251 for Opus).

### 6. No audio processing primitives

Nothing resamples, mixes, buffers jitter or detects tones. comms-pbx
needs, in its media path: resampling 8/16/48 kHz, mixing N streams
(conferences, whisper), a jitter buffer with packet-loss concealment,
tone generation (ringback, busy, per country), DTMF detection in audio
(Goertzel), silence/energy detection (voicemail, answering-machine
detection), and WAV reading/writing for prompts and recordings.

Would fix it: an `audio` (or `dsp-audio`) module of these primitives on a
plain PCM frame type, which #5's codecs and any media application share;
`codecs-media-container-wav` is already planned in todo.md.

### 7. No audio device capture and playback

system-native-macos reads Core Audio devices' names for system-info, but
no module opens a microphone or speaker. media-player-music shells out to
mpv for this reason. comms-pbx puts a softphone in the desktop UI and the
terminal UI (design D5); both need low-latency duplex audio: PipeWire/PulseAudio/ALSA on Linux, Core
Audio on macOS, WASAPI on Windows, sndio on OpenBSD.

Would fix it: `system-audio` (spec + per-OS sources like system-process-*):
list devices, open duplex streams with a callback per frame, device
change events; echo cancellation can come later.

### 9. No authentication building blocks

Same as comms-chat-team's gap #4 (still open at bb17675). comms-pbx needs
password hashing and TOTP for admin and user sign-in, tokens for remote
UIs, and OIDC sign-in later. (SIP digest authentication belongs with #1.)

### 10. No SMTP sender, no recurring schedules

- **SMTP**: no module sends e-mail (a search for `smtp` finds nothing).
  Voicemail-to-e-mail, missed-call and 911-dialled notifications, and
  fraud alerts need it: SMTP submission (587 with STARTTLS, 465) with
  auth, MIME with attachments, a retry queue. Any server application
  sending notifications needs the same.
- **Schedules**: xtend-time does calendar arithmetic but has no recurring
  rules. Time conditions ("Mon–Fri 09:00–17:30, closed on public
  holidays, in Europe/Berlin") need recurrence (iCalendar RRULE,
  RFC 5545), a "is this instant inside the schedule / when does it next
  change" query, and import of holiday calendars (ICS). Backups, reports
  and wake-up calls need cron-like schedules.

Would fix it: `networking-smtp` (client), and `xtend-time` schedules or a
`calendar` module with RRULE and ICS reading.

### 11. Local cannot be limited to Unix sockets; Credentials do not name the listener

Found building pbxd (milestone 1), at bb17675. `ClientsConfig.Local`
admits clients presenting nothing at `unix://` sockets **and** at `ws://`
listeners on the loopback interface, as `LocalIdentity`. app.md says why
the second is risky ("a proxy on this machine passing other machines'
connections on to a ws:// listener ... makes them local too"), and a PBX
is exactly where that happens: the web UI's WebSocket behind nginx or
Caddy on the same box. pbxd wants the Unix socket's clients to be the
machine's administrator and nobody else, and cannot say so.

So pbxd leaves Local off and decides in `Admit`. But `Credentials` do not
say which listener a client came through; pbxd infers a socket's client
from `Address` not parsing as host and port, which the readme states
("empty or the socket's over a Unix socket") but which reads as a guess.

Would fix it, either or both:
- `Local` per listener, or `LocalSockets bool` beside it, covering
  `unix://` only;
- `Credentials.Listener` (the address as configured) and
  `Credentials.Network` (`"unix"`, `"tcp"`), so Admit decides on facts.

### 12. TypeScript stubs do not compile for an API named Session (or Caller, Implementation, ...)

Found building pbxd's web UI, at 4c9f92a. `go run goframework.io/app-plugin/stub
-typescript ... Session ...` writes

```ts
import type { Caller, CallOptions, HandlerContext, Implementation, Session } from "app-client-typescript";
...
export interface Session { SignIn(...): ...; ... }
```

and tsc refuses it: "TS2440: Import declaration conflicts with local
declaration of 'Session'", then every use of the API's interface reads the
client's `Session` instead. An API named `Caller`, `CallOptions`,
`HandlerContext` or `Implementation` breaks the same way; `Session` is the
likely one (sign-in APIs). The Go stubs have no such problem.

comms-pbx renamed its API to `Auth`. Would fix it: the generator importing
the client's names under aliases no API can take (`import type * as
appclient from "app-client-typescript"`, then `appclient.Caller`), or
refusing such a name with a message naming the interface.

## What pbxd needs of #1–#7 and #10 (for the telephony design note)

Written 2026-11-03 after goframework.io took #1–#10 (its todo.md, ~02:50
and ~03:10), for the telephony and audio design note: what pbxd, a
back-to-back user agent (B2BUA) PBX, will call each module for. A plain
user agent (a softphone) needs a subset; a B2BUA needs the rest, and some
of it is easy to design out by accident. pbxd's own side (call engine,
call flow, routing) is in comms-pbx and calls these as a library; nothing
here is pbxd's policy.

### networking-sip (#1)
- **Transactions exposed, not only a UA.** pbxd answers an INVITE (server
  transaction) while placing others (client transactions) on other legs,
  relaying 1xx with or without SDP (180, 183 early media), propagating
  CANCEL both ways, and ending each leg on its own. A UA-only API ("call
  this URI", "answer") cannot express a B2BUA.
- **Forking.** One leg, N branches in parallel (a user's desk phone,
  softphone and browser ring together): first 2xx wins, the others get
  CANCEL; a 2xx arriving after another is ACKed and BYEd. Per-branch
  timers (ring groups' hunt steps).
- **Dialogs in full.** Early and confirmed; re-INVITE and UPDATE (RFC
  3311) either way (hold, codec change, transfers); glare (491) with
  RFC 3261's retry timers; session timers (RFC 4028); PRACK/100rel (RFC
  3262) for trunks that need it; REFER (RFC 3515) with NOTIFY sipfrag and
  Replaces (RFC 3891) parsing (attended transfer from phones).
- **Registrar's parts, not a registrar.** Parse REGISTER: Contacts with
  expires, `+sip.instance` and `reg-id` (RFC 5626), Path; 423 Interval
  Too Brief. The location service (who is where, per tenant) is pbxd's.
  Outbound registration as a client (trunks): refresh before expiry,
  re-register on failure with backoff, 423 handled, its state observable.
- **Sending to a registered contact over its own flow.** A phone behind
  NAT on TCP/TLS, and every browser (WSS), can only be reached over the
  connection its REGISTER came on: requests to that contact must go out
  over that connection (RFC 5626 flows, flow tokens), not a new one. This
  decides the transport layer's shape.
- **NAT.** `rport`/`received` (RFC 3581) on both sides; keep-alives (CRLF
  ping/pong, OPTIONS) with liveness reported; the address a request
  really came from beside what its headers claim.
- **Digest auth, both sides.** Server: challenges with MD5 and SHA-256
  (RFC 8760), qop=auth, nonces with expiry and `stale=true`, nonce-count
  replay checks; the credential looked up through a callback (pbxd keeps
  secrets per tenant). Client: answering trunks' challenges.
- **Which listener and which domain.** Each request with the local
  address and transport it came on and its Request-URI/To domain: pbxd
  picks the tenant by domain (design D6).
- **SUBSCRIBE/NOTIFY generically**, with the subscription state machine,
  for event packages pbxd fills in: dialog (BLF, RFC 4235), presence
  (PIDF), message-summary (MWI, RFC 3842).
- **Hooks on every message in and out** (with addresses and times): for
  pbxd's SIP ladder view (sngrep built in), and for per-peer quirks
  (rewriting a header for a carrier that wants it so) without forking the
  module.
- **Headers kept whole that pbxd passes on:** P-Asserted-Identity,
  Privacy, Diversion/History-Info, Identity (STIR/SHAKEN; pbxd passes it
  and shows verstat).
- **Robustness:** a fuzzed parser, message size limits, compact headers,
  multipart bodies; DNS SRV/NAPTR (RFC 3263) through networking-dns with
  failover between targets.
- **Scale for an appliance:** thousands of registrations, ~200 concurrent
  calls on a small box; the parser light on allocations.

### networking-sdp (#1)
- An offer/answer engine (RFC 3264) per leg: codec intersection in the
  local order of preference; **payload types differ per leg** (a dynamic
  PT on one side is another on the other), so the engine maps them;
  directions for hold (`sendonly`, `inactive`); `telephone-event` with its
  fmtp; `rtcp-mux`; re-offers that keep the m-line order and versions.
- The attributes the other modules need, read and written: `a=crypto`
  (SDES), `a=fingerprint` and `a=setup` (DTLS), ICE's `a=ice-*` and
  `a=candidate`, `a=ptime`.

### networking-rtp (#2)
- Sessions per leg on ports allocated from a configured range (pbxd's,
  and per endpoint: Asterisk 23 added that), RTP and RTCP or muxed.
- **Relay without decoding** between two legs, rewriting SSRC, sequence
  numbers and timestamps so the stream stays continuous for the far end
  across transfers and re-bridging, and the payload type per leg's
  mapping. Most calls (G.711 to G.711) are this, and it must be cheap.
- **Symmetric RTP latching** (send to where packets come from), with a
  strict mode that latches only on the address signalled or after the
  first packets match, against RTP injection.
- RFC 4733 events sent (with the end packets' redundancy) and received
  as events, apart from audio.
- RTCP sender/receiver reports and their figures (loss, jitter, RTT)
  given to the application: pbxd reports call quality (MOS) per leg.
- SRTP with SDES: AES_CM_128_HMAC_SHA1_80 and _32, AEAD_AES_128_GCM.
- A paced sender (one 20 ms frame per tick, from one clock) for what pbxd
  plays: prompts, music on hold, tones. No allocation per packet.

### networking-stun, -turn, -ice, -dtls, -webrtc (#3, #4)
- pbxd's side of a browser call: **ICE-lite** (pbxd has a public address
  or a known one behind NAT), DTLS-SRTP (RFC 5764) as server or client
  (`a=setup`), the fingerprint checked against SDP, rtcp-mux, BUNDLE of
  one audio stream; Opus and PCMU. pbxd is an endpoint, not an SFU.
- The GUI's and TUI's softphones (design D5) behind home NATs: full ICE
  with STUN and a TURN client.
- A STUN binding server pbxd can run for its own clients.

### codecs-audio-* (#5)
- One frame API: 20 ms of 16-bit mono PCM in, packets out, and back;
  decoders with packet-loss concealment called for a missing packet.
- G.711 µ-law/A-law; G.722 (16 kHz); Opus (voice, 8 to 48 kHz, FEC, DTX,
  a complexity setting). pbxd transcodes the browser's Opus to a trunk's
  G.711: dozens of these per core is the target.

### audio-dsp (#6)
- Resampling 8 ↔ 16 ↔ 48 kHz, fast enough for every transcoded call.
- **Mixing with mix-minus**: N participants, each hearing all but
  themselves (conferences; a supervisor's whisper heard by the agent
  alone, design D8).
- An adaptive jitter buffer handing out frames on the media clock, with
  concealment through the decoder's PLC.
- Tones by country (dial, ringback, busy, congestion, call waiting) as
  ITU-T E.180 describes them, cadences included.
- DTMF detection in audio (Goertzel, with twist and duration checks) for
  phones and trunks that send digits in band.
- Energy/silence detection (voicemail's end, answering-machine detection
  later); WAV read and write (8/16 kHz PCM, µ-law) for prompts,
  recordings and voicemail.

### system-audio-* (#7)
- Duplex streams at 20 ms or less with a callback per frame; devices
  listed, with plug and unplug events (a headset); the ringtone on one
  device (speakers) and the call on another (the headset); the device's
  rate given or converted. Echo cancellation can come later.

### networking-smtp and schedules (#10)
- SMTP: voicemail-to-e-mail with the recording attached (WAV), missed-call
  and emergency-call (Kari's Law) notifications; a queue that retries.
- Schedules: comms-pbx's own (internal/model's `Open`: weekly hours in a
  time zone less closed date ranges) moves onto xtend-time's when it
  exists; importing public holidays from .ics through
  codecs-text-icalendar is what admins will ask for next.

## Fixed

| # | Gap | Fixed by | Checked in comms-pbx |
| --- | --- | --- | --- |
| 8 | No database module for an application's own data (as comms-chat-team's #2) | data-sql (built 2026-11-03) | internal/store opens SQLite through `datasql.Open`, its schema in embedded migrations (`ReadMigrations`, `Migrate`), a database made before adopted from its user_version (`Baseline`), every change in `Update` (retried, one writer, readers beside it), errors told apart by `KindOf`; its tests, the service's under -race, and a pbxd reopening the night's database |
