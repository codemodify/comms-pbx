# What a PBX is and does: research for comms-pbx

Background for the design review of comms-pbx: an IP PBX in the class of
Asterisk + FreePBX, written in Go on the local goframework.io, shipped as
one daemon and three UIs (TUI, GUI, WUI). This report covers what such a
system is made of, what features the field expects, what is hard, and what
it means for us. Nothing here is decided; the decisions go in
`docs/design.md` after the review. Section 9 lists the questions the review
has to answer.

Researched 2026-11-03. Sources are at the end.

---

## 1. What a PBX is

A **PBX** (private branch exchange) is an organisation's own telephone
switch: it gives people internal extensions, connects them to each other
for free, shares a smaller number of outside lines (trunks) among them,
and decides what happens to every call coming in.

Today it is almost always an **IP PBX**: software speaking **SIP** for
signalling and **RTP** for audio over the LAN and the internet. The old
copper world (analog FXS/FXO ports, ISDN E1/T1 cards) survives only behind
gateways.

Three product shapes share the same core:

| Shape | Example | Who runs it |
| --- | --- | --- |
| **Engine** (toolkit, programmed by config/scripts) | Asterisk, FreeSWITCH | integrators, developers |
| **Appliance / turnkey PBX** (engine + admin GUI + provisioning) | FreePBX, 3CX, Yeastar, VitalPBX, Issabel | an office's IT person |
| **Hosted / multi-tenant** (one install, many companies) | FusionPBX on FreeSWITCH, Wazo, 3CX hosted, Kazoo | service providers, MSPs |

Around the PBX sit related boxes the field often bundles in: the **SBC**
(session border controller: the edge firewall for SIP), the **SIP proxy /
registrar** at scale (Kamailio, OpenSIPS), the **contact centre** (queues,
agents, wallboards), and **UC** (presence, chat, video, mobile apps).

**comms-pbx is the appliance shape**: engine and management in one
product, like FreePBX is to Asterisk, but in one Go codebase instead of a
PHP GUI generating config files for a C engine.

---

## 2. The landscape and what to learn from each

### Asterisk (Sangoma, GPLv2, C)
- The reference open-source PBX since 1999. Current: **Asterisk 22** (LTS)
  and **23** (standard). 23 is a stability release: per-endpoint
  maintenance mode, per-endpoint RTP port ranges, ARI call broadcast/claim,
  bundled pjproject 2.17.
- SIP is **PJSIP** (`chan_pjsip`); the old `chan_sip` was removed in 21.
  PJSIP's model is worth copying: **endpoint / AOR / auth / identify /
  registration / transport** are separate objects.
- Logic lives in the **dialplan** (`extensions.conf`): contexts,
  extensions, priorities, ~200 applications (`Dial`, `Queue`,
  `VoiceMail`, `ConfBridge`, `Playback`, `Read`, `AGI`...). Powerful,
  write-only for most people.
- Control interfaces: **AMI** (manager, TCP text protocol, events +
  actions), **AGI/FastAGI** (script drives one call), **ARI** (REST +
  WebSocket; the app owns the call's media and bridges). ARI is the modern
  way to build on Asterisk.
- Lesson: the engine is excellent and battle-tested; its configuration is
  the problem everyone pays FreePBX to hide. Security bulletins are
  regular (23.4.1, June 2026: ARI `FILE()` write bypass, PJSIP MWI
  over-read): a PBX is internet-facing C code, and memory safety matters.

### FreePBX (Sangoma, GPL + commercial modules, PHP)
- Web GUI over Asterisk. **FreePBX 17** (GA Aug 2024): Debian 12, PHP 8.2,
  Asterisk 21 default, install script instead of an ISO.
- Its value is the **object model** an admin understands: Extensions,
  Trunks, Inbound Routes, Outbound Routes, Ring Groups, Queues, IVRs, Time
  Conditions, Time Groups, Announcements, Follow Me, Paging, Parking,
  Conferences, Voicemail, Feature Codes, Music on Hold, CDR reports,
  Backup & Restore, Firewall, User Control Panel (UCP), Endpoint Manager
  (phone provisioning, commercial).
- Every routing object is a **destination**, and objects point at each
  other: an Inbound Route → Time Condition → (open) IVR → Queue → (timeout)
  Voicemail. The call flow is a **graph of typed nodes**. This is the
  single most useful idea to carry over.
- Lessons against it: config is generated into Asterisk files and
  "Apply Config" reloads them (two sources of truth); commercial modules
  fragment the product; PHP + MariaDB + Apache + Asterisk + Node is a lot
  of moving parts; upgrades are feared.

### FreeSWITCH (SignalWire, MPL, C) and FusionPBX
- Soft-switch built for scale and media (conferencing, transcoding,
  multi-tenant). Turned 20 in 2025; community branch v1.10 plus a
  commercial "Enterprise/Advantage" branch (20.25.x releases) only for
  paying customers, which worries the community.
- Control: **ESL** (event socket), XML dialplan, Lua/JS scripting,
  `mod_xml_curl` (fetch config per call over HTTP). **FusionPBX** is its
  multi-tenant GUI (domains = tenants).
- Lesson: multi-tenancy by **domain** from day one is much cheaper than
  adding it later; dynamic config fetched per call (not files) is the
  right model.

### Kamailio / OpenSIPS
- SIP proxies/registrars, not PBXs: route millions of registrations and
  hand calls to media servers. Lesson: keep the **SIP signalling layer
  separable from media** so a large install can split them later.

### 3CX (commercial, closed)
- The modern appliance benchmark. **V20** rewrote the call manager for call
  centre use, added a native Windows softphone, new admin console,
  multi-tenant contact centre, AI (voicemail transcription, call
  summaries) in updates, **CRM integration** (contact pop-up, call
  journaling, click-to-call; Salesforce, HubSpot, Zoho, Pipedrive, Odoo
  in Update 10), Call Flow Designer (visual IVR). Web client + mobile
  apps with push are central to its pitch.
- Lesson: users judge a PBX by its **clients** (web/mobile softphone,
  presence, chat) and by **zero-touch phone provisioning**, not by its
  engine.

### Yeastar, VitalPBX, Wazo, Issabel
- Yeastar P-Series: polished appliance; built-in **STIR/SHAKEN** signing,
  Linkus clients. VitalPBX: modern FreePBX alternative on Asterisk. Wazo:
  API-first, multi-tenant, on Asterisk with REST everywhere. Issabel:
  Elastix fork.
- Lesson: "API-first, every GUI action is an API call" (Wazo) is the
  pattern that maps directly onto goframework's daemon + generated stubs.

### Go ecosystem (for us)
- **sipgo** (emiago): fast SIP stack (RFC 3261 parser, transactions,
  dialogs, UDP/TCP/TLS/WS). **diago** (emiago): VoIP library on sipgo:
  SDP (RFC 8866), RTP/RTCP (RFC 3550), G.711, DTMF (RFC 4733), bridges,
  playback, recording. Still in development; WebRTC is a branch on pion.
- **pion** (`pion/webrtc`, `rtp`, `rtcp`, `srtp`, `dtls`, `ice`,
  `stun`, `turn`, `sdp`): complete, pure Go, MIT, widely used.
- Opus in pure Go: **pion/opus** (decoder, established), **thesyncim/gopus**
  (encode + decode, amd64/arm64 assembly, young). G.711 is trivial;
  G.722 is small; G.729's patents expired (2017) but pure-Go
  implementations are scarce.
- No Go project is a complete PBX. That is the opening.

---

## 3. The protocol stack a PBX must speak

### Signalling: SIP and friends
| Item | Why | Priority* |
| --- | --- | --- |
| SIP core, RFC 3261 (transactions, dialogs, UAS/UAC, **B2BUA**) | everything | P0 |
| SDP offer/answer (RFC 3264, 8866) | codec/port negotiation, hold (`sendonly`/`inactive`) | P0 |
| Transports: UDP, TCP, **TLS** (5061), **WebSocket/WSS** (RFC 7118) | phones use UDP; secure trunks TLS; browsers WSS | P0 (UDP/TCP/TLS), P0 (WSS for WUI phone) |
| Digest auth (RFC 2617/8760, MD5 + SHA-256) | REGISTER and INVITE challenges, trunk auth | P0 |
| REGISTER / registrar / location service; outbound registration to trunks | phones find the PBX; PBX logs into providers | P0 |
| NAT: `rport` (RFC 3581), symmetric RTP / "comedia", keep-alives (OPTIONS / CRLF, RFC 5626 outbound) | most phones and trunks are behind NAT | P0 |
| re-INVITE / UPDATE (RFC 3311), session timers (RFC 4028) | hold, codec change, dead-call detection | P0 |
| REFER (RFC 3515) + Replaces (RFC 3891) | blind/attended transfer from phones | P0 |
| PRACK / 100rel (RFC 3262), early media (183) | trunks, ringback from carrier | P1 |
| SUBSCRIBE/NOTIFY (RFC 6665): **dialog** (BLF, RFC 4235), **presence** (PIDF), **MWI** (RFC 3842) | busy lamps, voicemail light | P1 |
| P-Asserted-Identity, Privacy, Diversion / History-Info | caller ID to trunks, forwarded-call ID | P1 |
| SRV/NAPTR DNS (RFC 3263) | trunk failover | P1 |
| MESSAGE (RFC 3428) | SIP text, little used | P3 |
| Identity header (STIR/SHAKEN, RFC 8224/8588) | US caller-ID authentication | P2 (region-specific) |
| IAX2 | Asterisk-to-Asterisk legacy | no |
| H.323, MGCP, Skinny | legacy | no |

\* P0 = cannot ship without; P1 = expected of any real PBX; P2 = expected
of a competitive one; P3 = niche.

### Media
| Item | Why | Priority |
| --- | --- | --- |
| RTP/RTCP (RFC 3550), 20 ms packetisation, SSRC/sequence/timestamp handling | the audio itself | P0 |
| **G.711 µ-law / A-law** (PCMU/PCMA) | universal; every phone and trunk | P0 |
| **Opus** (RFC 6716/7587) | WebRTC's codec; best quality on bad networks | P0 for browser calls |
| **G.722** (wideband "HD voice") | desk phones' HD default | P1 |
| G.729 | old trunks/low bandwidth; patents expired | P3 |
| GSM, iLBC, Speex | legacy | no |
| DTMF: **RFC 4733** telephone-events; SIP INFO; in-band (Goertzel detection) | IVR menus, feature codes | P0 (4733), P1 (INFO, in-band) |
| **SRTP** with SDES (RFC 4568) | encrypted media to phones/trunks | P1 |
| **DTLS-SRTP + ICE + STUN/TURN** (WebRTC) | browser softphone in the WUI | P0 if WUI has a phone |
| Jitter buffer, packet-loss concealment, comfort noise (RFC 3389) | quality when transcoding/mixing | P0 (where media is touched) |
| Transcoding + resampling (8k ↔ 16k ↔ 48k) | Opus browser ↔ G.711 trunk | P0 |
| T.38 fax (and G.711 fax pass-through) | fax still exists in law, medicine, logistics | P2 |
| Video (H.264, VP8) pass-through | video phones, doorbells (intercom with camera) | P2 pass-through, no transcoding |
| RTCP-XR / MOS estimation | call-quality reporting | P2 |

### Key architectural choice: proxy vs B2BUA, media anchored vs not
- A **proxy** forwards SIP and lets phones send RTP to each other; cheap
  but can't record, transcode, hold with music, or survive NAT well.
- A **B2BUA** terminates each call leg and creates a new one; the PBX sees
  and controls everything. **Every PBX is a B2BUA**, and almost all
  **anchor media** (RTP flows through the PBX). Optional "direct media"
  (re-INVITE phones to talk to each other on the LAN) saves CPU.
- Media cost: G.711 relay is near-free; **transcoding and conferencing
  cost CPU** (Opus encode is the dominant cost). Sizing rule of thumb for
  Asterisk-class systems: hundreds of relayed calls per core, tens of
  Opus transcodes per core.

---

## 4. The feature catalogue

Grouped as an admin meets them (FreePBX/3CX vocabulary). Priority is a
proposal for the review to change.

### 4.1 Users, extensions, devices
| Feature | Notes | P |
| --- | --- | --- |
| Extension (number) ↔ user ↔ device(s) | one user, several devices ringing at once (desk phone, softphone, browser) | P0 |
| SIP credentials per device, generated strong secrets | toll-fraud defence | P0 |
| Caller ID: internal name/number, outbound CID per extension/route | | P0 |
| Device status: registered, contact, user agent, IP, RTT (qualify) | | P0 |
| Directory / phonebook (company + personal), dial-by-name | phones fetch XML/LDAP phonebooks | P1 |
| Presence / BLF | lamps on phones and status in clients | P1 |
| Hot desking / login-logout on shared phones | | P2 |
| Bulk import/export (CSV) | onboarding 200 users | P1 |
| User self-service portal (FreePBX UCP) | voicemail, forwarding, DND, recordings, call history | P1 (falls out of the WUI) |

### 4.2 Trunks (the outside world)
| Feature | P |
| --- | --- |
| SIP trunk by registration **or** by IP (identify by source address) | P0 |
| Trunk templates for common providers (Twilio, Telnyx, Bandwidth, Voip.ms, Sipgate, Vonage...) | P1 |
| Health: OPTIONS qualify, registration state, failover to next trunk | P0/P1 |
| Channel limit per trunk, concurrent-call caps | P1 |
| Number normalisation: E.164 in, local dial formats out, prefix strip/add | P0 |
| DIDs (direct numbers) owned by a trunk | P0 |
| Microsoft Teams Direct Routing / Zoom Phone BYOC (PBX as SBC) | P3 |
| Analog/ISDN through external gateways (configured as trunks) | P1 (comes free) |
| PBX-to-PBX trunks (branch offices) | P1 |

### 4.3 Inbound call flow (the destination graph)
| Node | What it does | P |
| --- | --- | --- |
| **Inbound route** | match DID (+ optional caller ID) → destination | P0 |
| **Extension** | ring a user's devices; on no-answer/busy → voicemail or another destination | P0 |
| **Ring group** | ring many: all at once, in order (hunt), memory hunt, random; confirm-calls for external members | P0 |
| **IVR / auto-attendant** | play greeting, take DTMF, branch per digit, direct dial, timeouts, retries | P0 |
| **Time condition / time group / holidays** | open/closed/lunch, per timezone, holiday calendars, manual override (feature code toggle) | P0 |
| **Announcement** | play a recording, then continue | P0 |
| **Voicemail** | leave a message for a mailbox | P0 |
| **Queue** (ACD) | see §4.6 | P1 |
| **Follow-me / find-me** | ring desk, then mobile, with confirm | P1 |
| **Caller-ID routing, blocklist/allowlist, anonymous-call rejection** | | P1 |
| **Language/set variable, CID prefix** ("Sales: ") | | P1 |
| **Conference** | drop into a bridge | P1 |
| **Callback** | hang up and call back (rare) | P3 |
| **Scripted node** (escape hatch: a plugin or script decides) | Asterisk's AGI/ARI equivalent | P1 |
| **AI voice agent / speech node** | stream audio to an LLM/ASR/TTS service | P2 |
| **Visual flow editor** (3CX Call Flow Designer) | the graph drawn | P2 (WUI/GUI) |

### 4.4 Outbound
| Feature | P |
| --- | --- |
| Outbound routes: dial patterns (`NXXNXXXXXX`, `011.`, `+.`), ordered trunks with failover | P0 |
| **Emergency route**: always allowed, emergency CID, notify admins (Kari's Law: direct dial 911 without prefix, on-site notification) | P0 in US deployments |
| Class of service / permissions per extension (internal, local, national, international, premium blocked) | P0 (toll fraud) |
| PIN codes / account codes for long-distance | P2 |
| Least-cost routing (rates per prefix) | P3 |
| Spending/rate limits per extension and trunk, international lock-out by default | P1 |

### 4.5 In-call and phone features
| Feature | P |
| --- | --- |
| Hold + **music on hold** (classes, per-route MOH) | P0 |
| Transfer: blind, attended (from phones via REFER, and by feature code `##`/`*2`) | P0 |
| Call forward: unconditional, busy, no-answer, unavailable | P0 |
| DND, call waiting | P0 |
| **Voicemail**: greetings (unavailable/busy/name/temp), PIN, menus, **voicemail-to-email** (attachment), MWI, shared mailboxes, retention | P0 |
| Feature codes (`*97` voicemail, `*72` forward, `*78` DND, ...) configurable | P0 |
| Call park (slots, timeout return, BLF on park slots) and directed/group **pickup** | P1 |
| **Call recording**: always / on-demand (`*1`) / per route/queue; pause for PCI; storage policy | P1 |
| **Conference bridges**: PIN, admin/user, mute, record, join/leave announcements, ad-hoc 3-way | P1 |
| **Paging / intercom** (auto-answer header, multicast RTP paging) | P1 |
| Speed dials, last-number redial, call-return (`*69`) | P2 |
| Wake-up calls, door-phone integration (relay open by DTMF) | P3 |
| Do-not-disturb / presence sync with chat (comms-chat-team) | P2 |

### 4.6 Contact centre (ACD)
| Feature | P |
| --- | --- |
| Queues: strategies (ring-all, least-recent, fewest-calls, round-robin with memory, random, linear), weights | P1 |
| Agents: static and dynamic members, login/logout/pause with reason codes, wrap-up time | P1 |
| Caller experience: MOH, position and estimated wait announcements, periodic messages, max wait → destination, **exit to voicemail/callback by key** | P1 |
| Join-empty / leave-when-empty rules, overflow, priority callers | P1 |
| Supervisor: **listen (spy), whisper, barge**; live wallboard | P2 |
| SLA, abandon rate, average wait/handle time reports | P2 |
| Skills-based routing, queue callback (keep place), outbound dialer | P3 |

### 4.7 Phones and clients
| Feature | P |
| --- | --- |
| **Auto-provisioning** of desk phones (Yealink, Poly, Grandstream, Snom, Fanvil, Cisco MPP): config templates served over HTTP(S)/TFTP, keyed by MAC; DHCP option 66; SIP multicast PnP (Yealink/Snom); BLF key layouts; firmware | P1 |
| **WebRTC softphone in the WUI** (browser places/receives calls) | P1 |
| **Softphone in the GUI** (desktop: needs audio capture/playback) | P2 |
| TUI softphone (terminal: possible with local audio, niche) | P3 |
| Mobile apps with push notifications (iOS PushKit/CallKit, Android FCM) | out of scope for now (as comms-chat-team D7) |
| Third-party softphones (Linphone, Zoiper, MicroSIP, Bria) with QR provisioning | P1 (comes free + QR) |
| Click-to-call (from WUI/GUI and API: PBX rings your phone, then dials) | P1 |
| Call history / CDR per user, missed-call list | P0 |
| Desktop notifications / screen pop with caller lookup | P2 |

### 4.8 Administration and operations
| Feature | P |
| --- | --- |
| Single source of truth: config in the database, applied live, no "reload" step | P0 (our advantage) |
| **CDR** (call detail records): from/to/DID/route/trunk/duration/billsec/disposition, linked legs (**CEL** event log for transfers) | P0 |
| **Live view**: active calls, registrations, trunk states, queue states (FOP/"operator panel") with hangup/transfer/spy actions | P0 (TUI is a natural fit) |
| **SIP trace / ladder diagram** per call (sngrep built in), RTP stats per leg | P1 (huge support win) |
| Logs, metrics (calls/sec, concurrent calls, MOS, registrations), Prometheus | P1 |
| Backup / restore (config + voicemail + recordings + prompts), scheduled, to disk/S3 | P1 |
| **Prompts / sound files**: upload, record via phone (`*`-code), TTS-generate, per-language packs | P0 (needs a base prompt set: licensing!) |
| Roles: admin, operator, supervisor, user | P1 |
| Upgrades: single binary replacement, DB migrations | P0 |
| **Multi-tenant** (tenants own extensions, numbers, routes, prompts) | review decision (§9) |
| Network setup wizard: public IP / NAT detection, ports, cert | P1 |
| Import from FreePBX (backup → our model) | P2 (growth lever) |

### 4.9 Integration and APIs
| Feature | P |
| --- | --- |
| Full management API (everything the UIs do) | P0 (it is how our UIs work) |
| **Call control API + events** (originate, transfer, hangup, park, spy; call/registration/queue events): AMI/ARI equivalent | P0 internal, P1 public |
| Webhooks on call events (ringing, answered, ended, voicemail) | P1 |
| **Media streaming API** (fork a call's audio over WebSocket to an app; inject audio back): what AI voice agents and real-time transcription use | P2 |
| CRM integration (contact lookup on ring, journaling) via a plugin interface | P2 |
| LDAP/AD user sync, SSO (OIDC) for admin/user login | P2 |
| Chat integration with comms-chat-team (presence, missed-call message, click-to-call from chat) | P2 |
| SMS/MMS via provider APIs | P3 |

### 4.10 AI features (where the market went in 2024–2026)
- Voicemail transcription and summary (3CX, Sangoma "Scribe"): P2.
- Call transcription and summary after recording: P2.
- Live voice agent as an IVR node (ASR → LLM → TTS, or a speech-to-speech
  model over a media stream), with barge-in: P2.
- TTS for prompts so admins type IVR greetings: P1 (cheap, big UX win;
  local engine or provider plugin).
All of these reduce to two primitives the core must have: **record/fork
audio** and **play/inject audio** on a call, plus a plugin boundary.

---

## 5. Security: a PBX is a target

Exposed PBXs are scanned constantly (SIPVicious/`friendly-scanner`):
REGISTER brute force, then **toll fraud** (calls to premium international
numbers, thousands of dollars per night). Expected defences:

| Defence | P |
| --- | --- |
| Strong generated SIP secrets; no weak/default passwords accepted | P0 |
| Built-in **fail2ban equivalent**: ban IPs after failed auth / scan patterns; allow-lists per extension (ACL by CIDR) | P0 |
| Rate limits on REGISTER/INVITE/OPTIONS per source; silent drop of unknown UAs optional | P0 |
| International/premium destinations blocked by default; per-extension spend/rate caps; alert on anomalies (calls at 3 a.m. to new countries) | P0/P1 |
| TLS + SRTP; certificates via ACME | P1 |
| Topology hiding (strip internal IPs/headers toward trunks) | P1 |
| GeoIP country blocking for SIP | P2 |
| Admin UI behind auth with TOTP, audit log of config changes | P1 |
| Memory safety (Go helps), fuzzing of the SIP parser and SDP | P0 (process) |
| STIR/SHAKEN: US carriers sign calls; since 2025 a provider must sign with its **own** certificate. A PBX mostly passes/receives the `Identity` header and shows verstat; signing itself only for those who are service providers | P2 |

---

## 6. Compliance and regulation (varies by country)

- **US Kari's Law (2020)**: an MLTS must allow dialing 911 **without a
  prefix** (no "9" first) and must **notify** a central point (front desk,
  security) when 911 is dialled. Applies to systems manufactured/installed
  after Feb 2020. → emergency number list that bypasses permissions and
  prefixes; notification destinations (page, call, chat, e-mail).
- **US RAY BAUM's Act §506**: a **dispatchable location** (address + floor/
  room) must reach the PSAP; for fixed devices since Jan 2021, non-fixed
  (softphones, roaming) since Jan 2022. In practice the PBX maps each
  device/location to an emergency CID (ELIN) that the carrier has
  registered with a location, or passes location (PIDF-LO) to an
  E911-capable trunk. → per-device/per-location emergency caller ID.
- **EU / UK**: 112/999 must work; GDPR governs recordings, CDRs and
  voicemail (retention limits, access, deletion). → retention policies per
  data type.
- **Call recording consent**: one-party vs two-party (all-party) consent
  jurisdictions; announce "this call may be recorded" per route/queue.
- **PCI DSS**: pause/resume recording while card numbers are spoken.
- **Lawful intercept**: carriers' problem, not an enterprise PBX's.

We should not claim legal compliance; we should ship the mechanisms and
document how to configure them.

---

## 7. What is hard (where PBX projects bleed)

1. **NAT and one-way audio.** Private IPs in SDP, phones behind NAT, the
   PBX behind NAT (needs its public address in SDP/Contact), symmetric
   RTP. The number-one support issue in every PBX forum.
2. **Interop quirks.** Every phone vendor and every carrier bends SIP
   differently (Contact rewriting, early media, PRACK, DTMF modes,
   re-INVITE handling, `Replaces`). Needs per-trunk/per-device knobs and
   a built-in SIP trace to diagnose.
3. **Real-time media in Go.** 20 ms ticks, GC pauses, per-call goroutines,
   jitter buffers; doable (pion and diago prove it) but must be designed:
   pooled buffers, no allocation in the hot path, a media clock per call.
4. **Transfers and call state.** Attended transfer with `Replaces`, a
   transfer of a call in a queue, parked calls, glare (both sides
   re-INVITE at once), forking (one INVITE ringing four devices). The call
   model must be a clean state machine of legs and bridges.
5. **DTMF.** Three transports, mismatched between legs; IVRs fail when
   it is wrong.
6. **Audio prompts.** A PBX needs hundreds of recorded prompts (digits,
   "please leave a message", "you are caller number"), in several
   languages. Asterisk's core sounds are under CC-BY-SA (Allison Smith);
   reuse is possible with attribution, or we generate our own with TTS.
7. **Phone provisioning.** Each vendor's config format, firmware and
   keys; templates must be maintained.
8. **Time.** Time conditions across DST and timezones, holiday calendars.
9. **Testing.** Needs a SIP test harness: scripted UAs (SIPp-style) and
   media checks, in CI.

---

## 8. What this means for comms-pbx

### 8.1 A first sketch of the architecture (to be reviewed)

```
 TUI ─┐                                       desk phones, softphones (SIP UDP/TCP/TLS)
 GUI ─┼─ app protocol (Unix socket /          browsers (SIP over WSS + WebRTC)
 WUI ─┘  loopback or wss + token) ──┐                  │
        (WUI page served by daemon) │                  │
                              ┌─────┴──────────────────┴─────────────┐
                              │              pbxd (daemon)            │
                              │  API (management + call control +     │
                              │       events), auth, roles            │
                              │  Config store (SQLite) ─ live, no     │
                              │       reload; audit log               │
                              │  Call engine: legs, bridges, the      │
                              │       destination graph, queues       │
                              │  SIP stack: transports, registrar,    │
                              │       trunks, dialogs, B2BUA, NAT,    │
                              │       security (bans, rate limits)    │
                              │  Media engine: RTP/SRTP, codecs,      │
                              │       jitter, DTMF, mixing, playback, │
                              │       recording, ICE/DTLS (WebRTC)    │
                              │  Services: voicemail, CDR/CEL,        │
                              │       provisioning (HTTP/TFTP),       │
                              │       e-mail, backups, metrics        │
                              │  Plugins: scripted nodes, CRM, AI,    │
                              │       TTS/ASR (goframework app-plugin)│
                              └─────────────┬────────────────────────┘
                                            │ SIP + RTP
                                     SIP trunk providers
```

- Unlike comms-chat-team, a PBX has **no per-user client daemon**: the
  admin UIs talk to `pbxd` directly (locally over the Unix socket, remotely
  over `wss://` with a token), as commander's UIs talk to its daemon.
  Whether a user-side softphone in the GUI needs a local helper is a
  review question (§9).
- One binary for signalling + media is right for the appliance size
  (≤ ~1 000 extensions, ≤ ~200 concurrent calls); keep the SIP/media
  boundary clean so they can split later.

### 8.2 goframework.io: what we use and what is missing

What the framework covers well for us: daemon life cycle and OS services
(`app`, `app-as-service(-w-plugins)`, `system-service-*`), the UI ↔ daemon
protocol with Go + TypeScript stubs (`app-spec`, `kit/clienthost`,
`app-plugin/client`, `app-client-typescript`), plugins (`app-plugin`),
HTTP/WebSocket/TLS/ACME (`networking-http-server`, `-websocket`,
`-connections`, `-acme`), DNS incl. SRV/NAPTR (`networking-dns`), the
three UI toolkits (`terminal-ui*`, `desktop-ui*`, WUI via TypeScript), the
TUI over SSH or the web (`terminal-ui-serve-ssh/-web`, handy for a
headless PBX box), logging/metrics/Prometheus, `vfs` (recordings and
voicemail on disk or S3, backups), `config-*`, `resilience` (rate
limits, backoff), `events`, `flow`, `xtend-*`, `dsa-*` (priority queues for
timers and ACD), `debug-agent`.

What is **missing**, recorded in [../../goframework-gaps.md](../../goframework-gaps.md):
SIP/SDP, RTP/RTCP/SRTP, STUN/ICE/TURN and DTLS (WebRTC), audio codecs for
real time (G.711, G.722, Opus), audio DSP (resampling, mixing, jitter
buffer, tones and DTMF detection), audio device capture/playback (GUI
softphone), a database module and authentication (both already reported by
comms-chat-team), an SMTP sender (voicemail-to-e-mail), and recurring
schedules / holiday calendars (time conditions).

Third-party candidates until the framework has them: `emiago/sipgo`
(+ maybe `diago`) for SIP, `pion/*` for RTP/SRTP/ICE/DTLS/STUN,
`pion/opus` or `gopus` for Opus, `modernc.org/sqlite`. The design review
should decide per item whether we wait, wrap a third-party library, or
write it here in a shape that can move into goframework.

### 8.3 Where comms-pbx can be better than FreePBX/Asterisk
1. **One binary, one source of truth**: no generated config, no reload,
   no PHP/MariaDB/Apache/Asterisk stack; upgrades = replace binary.
2. **Memory-safe SIP/media** in Go, fuzzed.
3. **API-first**: every UI action is an API call with generated stubs;
   the same API is the integrator's AMI/ARI replacement.
4. **Built-in diagnostics**: SIP ladder, RTP stats, "why did this call go
   there" trace through the destination graph.
5. **Security by default**: bans, rate limits, international lock-out,
   strong secrets, from first boot.
6. **Three UIs**: a TUI operator panel over SSH on a headless box is
   something no competitor offers well.
7. **Free and complete**: no commercial modules for provisioning, queues
   or backups.

---

## 9. Questions for the design review

1. **Target size and audience**: small office (≤ 50 ext.), SMB (≤ 1 000),
   or service provider? Decides multi-tenancy, HA and SIP/media split.
2. **Multi-tenant from day one?** (FusionPBX/Wazo model) Cheap now,
   expensive later.
3. **Own SIP/media stack vs sipgo/diago/pion**, and how much to push into
   goframework (networking-sip, networking-rtp, codecs-audio-*)?
4. **Softphones**: browser phone in the WUI (WebRTC) in v1? GUI softphone
   (needs goframework audio I/O)? TUI softphone at all? Or the UIs are
   admin/operator only and users use desk phones / third-party
   softphones?
5. **Which UI is for whom**: TUI = admin + live operator panel; WUI =
   admin + user portal + browser phone; GUI = desktop operator console +
   softphone? 
6. **Call flow model**: FreePBX-style typed destination graph only, or
   also a scripting layer (Lua/JS/Go plugin) for the long tail?
7. **Contact centre depth** in v1: basic queues only, or agents,
   supervisor spy/whisper, wallboards?
8. **Phone provisioning** in v1, and which vendors first?
9. **Regions**: US-first (E911, STIR/SHAKEN), EU (GDPR retention), both?
10. **Prompts**: reuse Asterisk core sounds (CC-BY-SA, attribution) or
    generate our own with TTS?
11. **AI**: transcription/voice agents as plugins in v1 or later?
12. **Integration with comms-chat-team** (presence, click-to-call,
    missed calls in chat): now or later?
13. **Fax (T.38)** and **video**: in or out?
14. **HA**: active/standby in v1, or backup/restore only?
15. **Licence**: same as the sibling projects (The Free License)?

---

## Sources

- Asterisk 23 changes: [ChangeLog 23.4.0](https://downloads.asterisk.org/pub/telephony/asterisk/old-releases/ChangeLog-23.4.0.md), [Asterisk 23.1.0 announcement](https://www.asterisk.org/?p=10603), [Asterisk 23 overview (DEV)](https://dev.to/jackmorris10/a-quick-look-at-what-asterisk-2300-brings-to-developers-47h1), [23.4.1 security advisories (Full Disclosure)](https://seclists.org/fulldisclosure/2026/Jul/7)
- FreePBX 17: [Sangoma KB: FreePBX 17](https://sangomakb.atlassian.net/wiki/x/AQA9DQ), [AlternativeTo: FreePBX 17 launch](https://alternativeto.net/news/2024/8/freepbx-17-launches-with-debian-12-php-8-2-and-enhanced-cloud-deployment-options), [Community: 17 vs 16](https://community.freepbx.org/t/looking-for-a-comparison-new-features-in-freepbx-17-vs-16/100527)
- FreeSWITCH: [Wikipedia](https://en.wikipedia.org/wiki/FreeSWITCH), [SignalWire 2025 year in review](https://signalwire.com/blogs/freeswitch/2025-year-in-review), [FreeSWITCH Enterprise v20.25.4](https://support.signalwire.com/portal/en/community/topic/freeswitch-enterprise-v20-25-4-oct-27-2025-%E2%80%94-release-announcement), [ClueCon 2025](https://www.cluecon.com/post/cluecon-2025-wrap-up-celebrating-20-years-of-freeswitch)
- 3CX: [Pro edition features](https://www.3cx.com/phone-system/pro-edition/), [ITPro: V20 Update 5](https://www.itpro.com/technology/artificial-intelligence/ai-everywhere-whats-new-with-3cx-v20-update-5), [ITPro: V20 Update 9](https://www.itpro.com/business/voip/hey-good-looking-all-change-for-3cx-v20-update-9), [Introducing 3CX V20](https://msp-channel.com/news/67316/introducing-3cx-version-20)
- Go libraries: [emiago/diago](https://github.com/emiago/diago), [pion/opus](https://pkg.go.dev/github.com/pion/opus), [thesyncim/gopus](https://pkg.go.dev/github.com/thesyncim/gopus)
- 911: [FCC 19-76 Report and Order](https://docs.fcc.gov/public/attachments/FCC-19-76A1.pdf), [Federal Register 2019-20137](https://www.govinfo.gov/content/pkg/FR-2019-12-05/html/2019-20137.htm), [Telos Alliance compliance note](https://docs.telosalliance.com/docs/karis-law-and-ray-baums-act-compliance)
- STIR/SHAKEN: [Mondaq: third-party signing rule](https://www.mondaq.com/unitedstates/telecoms-mobile-cable-communications/1669736/fccs-third-party-rule-compliance-deadline-is-september-18-2025-vsps-with-stirshaken-requirements-must-ensure-that-calls-are-signed-with-their-own-certificates), [Bandwidth: attestation](https://www.bandwidth.com/blog/abcs-of-attestation-and-analytics/), [PortSIP: configuring STIR/SHAKEN](https://support.portsip.com/portsip-pbx/portsip-pbx-administration-guide/27-stir-shaken/configuring-stir-shaken), [Yeastar: built-in STIR/SHAKEN](https://www.yeastar.com/de/blog/built-in-stir-shaken-with-yeastar/), [FreePBX community: end of third-party authentication](https://community.freepbx.org/t/reminder-ending-of-3rd-party-authentication-for-stir-shaken-june-20th-2025/104711)
- Protocol facts (SIP, SDP, RTP, SRTP, WebRTC, DTMF RFC numbers), PBX feature vocabulary and the "what is hard" list come from the IETF RFCs named inline and from established Asterisk/FreePBX/FreeSWITCH documentation, not re-fetched for this report.
