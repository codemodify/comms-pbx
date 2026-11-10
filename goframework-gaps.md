# goframework.io gaps found building comms-pbx

Gaps and rough edges in goframework.io hit while building this IP PBX
(daemon, terminal UI, desktop UI, web UI), for the framework's
maintainers. Each entry says where it was verified and what would fix it.
New findings are appended under **Open** as they turn up; numbers are
never reused, so a number always means the same gap.

comms-pbx builds against the local goframework.io workspace at
`~/go/src/goframework.io`, last checked at **dbcd6f4** (2026-11-07).

Entries #1–#10 were found during research
([docs/research/pbx.md](docs/research/pbx.md)), before any code: each is
something a PBX needs and a framework could hold for any application,
checked against the workspace's module list, readmes, todo.md and a
search of its sources. They will be re-checked against code once
comms-pbx uses the modules around them, and some may be withdrawn if the
design review keeps the feature out of scope.

## Where the framework stands (2026-11-07)

Read from goframework.io's todo.md and its modules at dbcd6f4: every gap
this file filed is fixed. #1–#7 are built and moved to Fixed, each with
the framework's own note on how pbxd stands on it. pbxd's telephony
(milestones 2–4) stands on them: #1's registration is adopted (milestone
2, 2026-11-07), #1's calls and #2, #5 (G.711) and #6 in part with the
first calls (2026-11-09); the rest comes later:
- #1: `networking-sip` part 2 (472d5a5, then 3xx, sequential forking by
  q, INFO packages): dialogs, forking, the registrar's parts, client
  registration, SUBSCRIBE/NOTIFY, RFC 3263; tested against Asterisk 22,
  Kamailio, SIPp, baresip and linphone. Its note for pbxd: baresip 1.1.0
  gives up at SHA-256 before MD5, so pbxd needs a per-device digest
  algorithm.
- #2: `networking-rtp` with SRTP, the relay, the paced clock, RFC 4733,
  RFC 6464 levels, RTCP XR and multicast paging.
- #3, #4: STUN, TURN's client, ICE (lite and full), DTLS 1.2 both roles,
  and `networking-webrtc` (JSEP, BUNDLE, DTLS-SRTP) for the WUI's
  browser phone.
- #5: G.711, G.722, comfort noise, Opus (decoder and encoder).
- #6: `audio-dsp`: resample, mix, jitter, tones, DTMF, level,
  answering-machine detection, echo.
- #7: `system-audio-*` on Linux, the BSDs, macOS and Windows.
- The framework's report of a bug of ours (a `DateRange` without `To`
  never closing) was already fixed by the xtend-time adoption:
  `normalizeSchedule` and `ScheduleOf` read it as one day.

## Open

None.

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
| 1 | No SIP stack | networking-sip d2f37cd, 472d5a5; networking-dns f76536b (NAPTR); networking-sdp 3306eb0 (built 2026-11-03 to 11-05) | registration adopted (milestone 2, 2026-11-07): internal/sipserver runs sip.New on pbxd's listeners with Incoming asking the guard (bans, and per-source rates on resilience's Limiter), digest.NewServer with a per-tenant Lookup of HA1s and AlgorithmsFor the device's choice (its note: baresip 1.1.0 and MD5), ParseRegister and Accept with pbxd's location service, each binding's flow forgotten at Observe's FlowClosed, dialog.Qualify over the flow each minute; tested on siptest's network (phones over UDP and TCP, 423, 403s, a guesser banned, MD5 alone, qualify) and live with siptest's phone on the real network. Calls adopted (2026-11-09): dialog.Answer for each caller (Accept, Ring, Reject; re-INVITEs through Settings.OnRequest and Respond), dialog.NewFork to ring an extension's phones over their flows (Progress for the 180, Wait, Cancel), ByFlow for phones behind NAT; tested on siptest's phones. Transfers adopted too: AcceptRefer and ParseReferTo, the Replaces matched against pbxd's own legs by DialogID. Trunks adopted too: dialog.Register with digest.NewClient (registered against a second pbxd, live). Subscriptions: AcceptSubscription and MessageSummary for message-waiting. Hunt is not used yet. The framework's plan for the rest: sip.New with a listener per tenant; dialog.Answer per caller, dialog.NewFork to ring a user's bindings over their flows; ParseRegister and Accept with pbxd's location store; digest.Server with a per-tenant Lookup; dialog.Register for trunks; AcceptSubscription for BLF, presence and MWI; siptest for the harness |
| 2 | No RTP/RTCP or SRTP | networking-rtp d8da99d, 4e84097, c300746 (built 2026-11-03 to 11-05) | adopted for calls (2026-11-09): internal/media's legs are rtp.NewSession on pbxd's range, SetPayload and SetRemote from sdp.Negotiate's agreement (sdp.Answer, sdp.Offer, Reoffer through Local.Previous), relayed by rtp.NewTranslator over sdp.Map, prompts and digits (dtmf.Sender) paced by one rtp.Clock, digits read by dtmf.Receiver; tested over loopback and live. SRTP, Stats for MOS and Rebase on transfer are not used yet. The framework's plan was: rtp.NewSession per leg, keys from sdp.Negotiate, G.711 relayed by rtp.NewTranslator, prompts and hold music through one rtp.Clock, dtmf.Receiver and Sender, Stats for each leg's MOS |
| 3 | No NAT traversal: STUN, TURN, ICE | networking-stun 75a33bf, networking-turn 85b6589, networking-ice 59e48ca, 67e2e6a | not adopted yet: ICE-lite for browsers and softphones, the full agent with STUN and TURN for the GUI's and TUI's softphones |
| 4 | No DTLS, so no WebRTC media | networking-dtls 7e36dac, 46a0474; networking-webrtc e259559 | not adopted yet (the WUI's browser phone) |
| 5 | No real-time audio codecs | codecs-audio-g711 b54306a, codecs-audio-cn 6efb693, codecs-audio-g722 04370c3, codecs-audio-opus d9803e4, e0585fc, 6ec68a8 | G.711's Law adopted (2026-11-09): prompts encoded, recordings decoded; transcoding (G.722, Opus) not yet |
| 6 | No audio processing primitives | audio-dsp 85642b2, 94c6a23 (amd); codecs-container-wav c3a06f0 | in part (2026-11-09): resample (prompts to 8 kHz), tones (voicemail's beep), codecs-container-wav (prompts read, messages written); not yet: jitter, tones by tenant country, in-band DTMF, conferences' mix, resampling, voicemail's silence |
| 7 | No audio device capture and playback | system-audio-spec, -pulse, -all, -cli; -windows, -macos, -netbsd and others since | not adopted yet (the GUI's and TUI's softphones, design D5) |
| 8 | No database module for an application's own data (as comms-chat-team's #2) | data-sql (built 2026-11-03) | internal/store opens SQLite through `datasql.Open`, its schema in embedded migrations (`ReadMigrations`, `Migrate`), a database made before adopted from its user_version (`Baseline`), every change in `Update` (retried, one writer, readers beside it), errors told apart by `KindOf`; its tests, the service's under -race, and a pbxd reopening the night's database |
| 9 | No authentication building blocks (as comms-chat-team's #4) | the auth-* family: auth-password, auth-totp, auth-oauth2, auth-oidc (built 2026-11-03) | internal/auth hashes and verifies passwords with auth-password's `Hasher` (Argon2id at the defaults, rehash on sign-in, `VerifyMissing` for unknown logins); the password rule and session tokens stay pbxd's (auth.md leaves sessions to the application). TOTP and OIDC wait for pbxd's 2FA and SSO. PBKDF2 hashes made before are not read (auth.md leaves PBKDF2 out); nothing was deployed, so none needed |
| 10 | No SMTP sender, no recurring schedules | networking-smtp; xtend-time's schedules and codecs-text-icalendar (built 2026-11-03) | schedules: internal/model's `Open` is xtend-time's `Schedule.At` (hours past midnight, DST by RFC 5545's rule, the next change in Trace's words); tested across the night DST ends. SMTP adopted (2026-11-09): voicemail's notices through smtp.Queue on a vfs-source-disk store in the data folder, built as codecs-text-email Messages with the recording attached; tested with the queue replaced by a function, not yet against a real submission server |
| 11 | Local cannot be limited to Unix sockets; Credentials do not name the listener | app-spec: `ClientsConfig.LocalSockets`, `Credentials.Listener` and `Network` | pbxd sets `LocalSockets` and its Admit no longer infers a socket's client from its address; the service's tests (the socket's client the administrator, a ws:// loopback client anonymous) and the GUI's |
| 12 | TypeScript stubs do not compile for an API named Session (or Caller, Implementation, ...) | app-plugin 31cf02e, app-client-typescript 78e766b | pbxapi.ts regenerated and built; the API stays `Auth` (a rename would change every client for nothing) |
