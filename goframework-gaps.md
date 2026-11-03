# goframework.io gaps found building comms-pbx

Gaps and rough edges in goframework.io hit while building this IP PBX
(daemon, terminal UI, desktop UI, web UI), for the framework's
maintainers. Each entry says where it was verified and what would fix it.
New findings are appended under **Open** as they turn up; numbers are
never reused, so a number always means the same gap.

comms-pbx builds against the local goframework.io workspace at
`~/go/src/goframework.io`, last checked at **144b817** (2026-11-03).

Entries #1–#10 were found during research
([docs/research/pbx.md](docs/research/pbx.md)), before any code: each is
something a PBX needs and a framework could hold for any application,
checked against the workspace's module list, readmes, todo.md and a
search of its sources. They will be re-checked against code once
comms-pbx uses the modules around them, and some may be withdrawn if the
design review keeps the feature out of scope.

## Where the framework stands (2026-11-03, midday)

Read from goframework.io's todo.md and its modules at 144b817:
- #1: `networking-sip` part 1 built (messages, flows over UDP, TCP, TLS,
  WS, WSS, the transactions, digest both ways), `networking-sdp` built;
  part 2 next (dialogs, forking, **the registrar's parts**,
  subscriptions, RFC 3263). pbxd's registration waits for part 2.
- #2: `networking-rtp` not built yet: calls with audio wait for it.
- #3: `networking-stun`, `-turn` (client), `-ice` exist.
- #5: `codecs-audio-g711` and `-cn` built; Opus's decoder dispatched.
- #6, #7: `audio-dsp` and `system-audio-*` dispatched.
- #8–#12: fixed, and adopted where pbxd uses them (see Fixed).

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
- Schedules: on xtend-time's since 2026-11-03 (Fixed, #10); importing
  public holidays from .ics through codecs-text-icalendar is what admins
  will ask for next.

## Fixed

| # | Gap | Fixed by | Checked in comms-pbx |
| --- | --- | --- | --- |
| 8 | No database module for an application's own data (as comms-chat-team's #2) | data-sql (built 2026-11-03) | internal/store opens SQLite through `datasql.Open`, its schema in embedded migrations (`ReadMigrations`, `Migrate`), a database made before adopted from its user_version (`Baseline`), every change in `Update` (retried, one writer, readers beside it), errors told apart by `KindOf`; its tests, the service's under -race, and a pbxd reopening the night's database |
| 9 | No authentication building blocks (as comms-chat-team's #4) | the auth-* family: auth-password, auth-totp, auth-oauth2, auth-oidc (built 2026-11-03) | internal/auth hashes and verifies passwords with auth-password's `Hasher` (Argon2id at the defaults, rehash on sign-in, `VerifyMissing` for unknown logins); the password rule and session tokens stay pbxd's (auth.md leaves sessions to the application). TOTP and OIDC wait for pbxd's 2FA and SSO. PBKDF2 hashes made before are not read (auth.md leaves PBKDF2 out); nothing was deployed, so none needed |
| 10 | No SMTP sender, no recurring schedules | networking-smtp; xtend-time's schedules and codecs-text-icalendar (built 2026-11-03) | schedules: internal/model's `Open` is xtend-time's `Schedule.At` (hours past midnight, DST by RFC 5545's rule, the next change in Trace's words); tested across the night DST ends. SMTP waits for voicemail-to-e-mail |
| 11 | Local cannot be limited to Unix sockets; Credentials do not name the listener | app-spec: `ClientsConfig.LocalSockets`, `Credentials.Listener` and `Network` | pbxd sets `LocalSockets` and its Admit no longer infers a socket's client from its address; the service's tests (the socket's client the administrator, a ws:// loopback client anonymous) and the GUI's |
| 12 | TypeScript stubs do not compile for an API named Session (or Caller, Implementation, ...) | app-plugin 31cf02e, app-client-typescript 78e766b | pbxapi.ts regenerated and built; the API stays `Auth` (a rename would change every client for nothing) |
