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

### 8. No database module for an application's own data

Same as comms-chat-team's gap #2 (still open at bb17675). comms-pbx keeps
its whole configuration (extensions, trunks, routes, the call-flow
graph), CDRs and voicemail index in SQLite, so the daemon has one source
of truth applied live. Until then: `modernc.org/sqlite` with our own
migrations.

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

## Fixed

None yet.
