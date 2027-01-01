# Versioning and rolling-upgrade compatibility

> **What:** Versioning and rolling-upgrade compatibility: surfaces,
> negotiation, import validators, downgrade and refusals. **When:** Before
> changing a wire or on-disk version, or upgrade behavior. **Sections:**
> Surface table; Where negotiation happens (gap G7); EM08 implementation
> decisions; EM09 implementation decisions; EW2 version gate; Per-connection readiness binding;
> Source-version import validators; Whole-unit upgrade; Downgrade refusal; and
> 3 more. This summary is not normative; the text below decides.

Status: specification, task EM07 (`rr3` track of the emergency/membership
split), 2026-12-13, pre-zq3. EM08 has implemented the negotiation package
(`internal/compat`) and the E2 Hello, greeting and message codecs
(`internal/transport/emergency_codec.go`); see [EM08
decisions](#em08-implementation-decisions). EM09 has implemented the read-only
on-disk inventory (`internal/compat/inventory`), the cross-version golden
matrix and sim [M03](Simulation.md#mixed-version-scenario-m03-em07)
(`internal/compat/simtest`); see [EM09
decisions](#em09-implementation-decisions). [EW2](#ew2-version-gate) adds an optional
version gate to the live Endpoint and normal replication daemon. Decisions in this document are marked
*decided 2026-12-13 under the owner's delegation; the owner may override*.

This document collects every versioned surface in one place and fixes the
rules that span them: where a version is chosen, how a session binds it, how a
newer unit imports older bytes, how a whole unit upgrades, and how every
reader refuses what it does not support. It changes no byte layout, golden,
codec or reader. Where it cites a layout it repeats the version only; the cited
spec stays normative for the bytes.

Emergency format 2.0 (E2) stays **reserved**: its schemas exist in
[Emergency-format](Emergency-format.md) but are written over v1 normal, not
normal3 (gap G1). How E2 composes with normal3 (refs, authority tag, cuts,
outside-origin streams) belongs to EM01. This document only fixes the
version-level rules E2 must obey when EM01 lands.

## Surface table

"Refusal" is what a reader does with any other version. Every refusal below
preserves the bytes: no reader rewrites, formats, skips, truncates or deletes
state it cannot read ([Journal-format](Journal-format.md) l.143–148,
[Emergency-format](Emergency-format.md) l.891–894).

| # | Surface | Defined at | Reader | Accepts | Refusal |
|---|---|---|---|---|---|
| S1 | Journal v1 record (`HFSJREC`, 144-byte header) | Journal-format l.104–105 (major 1), l.143–148 | `internal/journal/record` v1 codec, `internal/journal/segment` | major 1, minor 0 only | Unsupported format: stop before replay/serving, preserve bytes, never scan past (l.143–148, l.906) |
| S2 | Journal v1 segment path `journal/segments/…` | Backing-store l.158–159 | v1 segment reader | v1 frames only | Unsupported version stays untouched (Journal-segments l.130) |
| S3 | Normal3 record (`HFSNREC` 3.x) | Normal-format l.57–70 (major 3, minor 0); per-kind minors in the kind registry l.115–137 and at l.317–332, l.638–648, l.717–719 | `record.DecodeNormal` (`normal_codec.go:215`, `normal_lifetime_validate.go:5–23`) | major 3 and exactly the minor defined for the frame's kind (0 for kinds 1–13, but 7 for a kind-12 report with cut ends; 1 for 14, 15, 17, 18, but 6 for a kind-14 report with a floor; 2 for 19, 32, 33, 3 for 28, 29, 40–53, 4 for 24–26); a later, earlier or mismatched minor is rejected, so a kind-1 frame labelled 3.1 and a kind-19 frame labelled 3.0 both fail | Stop decoding; v1 and E2 bytes rejected (Normal-format l.12–13, l.104–107) |
| S4 | Normal3 objects (`HFSNOBJ` 3.0 kind 1 authority, kind 2 closure checkpoint) | Normal-format l.109–113, l.691–696 | `record` normal object codec | 3.0 | Same as S3 |
| S5 | Normal3 control body (`HFSNCTL` 3.0) | Normal-format l.407–412 | `record.DecodeControl` | 3.0 | `HFSNREC` reader rejects `HFSNCTL` and the reverse (l.412–413) |
| S6 | Normal3 origin-source path `origin-v3/…` | Normal-format l.262–264 | `segment.OriginSource` | normal3 frames only | Unknown names refused by the anchored opener (Checkpoints l.312–313) |
| S7 | Normal3 private markers (`HFSNRCLM`, `HFSNSTGI`, `HFSNSTGD`, `HFSNROOT`, each version 1) | Checkpoints l.311–315, l.522–528 | `internal/retention`, `internal/replication/receiver` | version 1 | Fail closed, file preserved |
| S8 | E2 journal (`HFSJREC` major 2) and `/v2/` segment path | Emergency-format l.123–130 | none yet (EM01/`rw3`) | — (reserved) | A v1 reader rejects major 2 (Journal-format l.143); a normal3 reader rejects it (Normal-format l.12) |
| S9 | E2 object (`HFS2OBJ` 2.0) | Emergency-format l.29–35 | none yet | — (reserved) | Unknown versions/kinds/tags/features fail closed (Emergency-format l.28) |
| S10 | Transport envelope and greeting 1.0 (`HFST` protocol 1.0, HELLO journal 1.0) | Transport l.57–67, l.103–114; code `transport/handshake.go:43–64` | `transport.Endpoint` | protocol 1.0, journal 1.0 exactly | Connection fails before a session exists (Transport l.57–59; `handshake.go:57`) |
| S11 | Normal3 capability `HFSNCAP` | [Transport](Transport.md#normal-control-carriage-r01-addendum) | `transport` normal codec, `Negotiator` and `compat` | Exact match. 1 for records, 3 for the base runtime with tag 22, 7 adds transactions, 15 also adds one order. 67 adds only M1 tag 23 to the base, 79 adds it to 15. | Other values fail before stream traffic. 18 is for the separate [takeover session](Takeover/12-participant-messages.md#the-takeover-session), not looked at by this gate |
| S12 | Normal3 runtime HELLO (`HFST` protocol 3.0, 72-byte body) | [Transport](Transport.md#normal-control-carriage-r01-addendum) | `transport` normal codec and `transport.Endpoint` with `Config.Normal` (off by default) | protocol 3.0, journal 3.0, `HFSNCAP` features 3, 7, 15 or 67 as S11 | 1.0 rejects tags 22 and 23 and journal 3.0 |
| S13 | E2 Hello (`HFSWIRE2` 2.0, feature 1 `emergency-2`; 2.1, features 3, Emergency-format D1) | Emergency-format l.13–18, l.811–816, l.1863 | `transport` E2 codec and `compat` (EM08; no Endpoint sends it) | — (reserved) | Peer without exact match gets status 5 unsupported version (l.827); a v1 peer never receives a v2 unit (l.816–817) |
| S14 | Store marker `format.json` (`HOMELABFS-STORE`) | Backing-store "Version 1 private layout" (major 3, minor 0 since `g55`: block checksums in `data/index.db`, `HFSIDX` 1; since S4b (`m55`) `HFSIDX` 2.0 with the catalog buckets and the checkpoint record, a derived cache: a 1.x index is removed unread at start and rebuilt, a 2.x reader refuses 1.x, the store marker stays 3.0); E2 major 2 at Emergency-format l.866–873 | `storage.Open` (`storage/format.go`) | exactly major 3, minor 0, matching role, volume and root; 1.0 refused (no migration) | `fsapi.Invalid` mismatching marker; a v1 reader rejects major 2 before payloads (Emergency-format l.873); `compat/inventory` classifies 3.0 with capability `Store3`; `index.db` (HFSIDX 1 or 2) is a derived cache the inventory does not classify and leaves unchanged (`TestIndexHFSIDX2NotClassified`) |
| S15 | Object identity `identity.json` (`HOMELABFS-OBJECT`) and allocation (`HOMELABFS-ALLOCATION`) | Backing-store l.177–178; Storage-implementation l.97–98 | `internal/storage` | major 1 | Conflicting descriptors are corruption, preserved (Backing-store l.179–180) |
| S16 | Catalog (`HOMELABFS-CATALOG`) | Storage-implementation l.148–154; E2 major 2 at Emergency-format l.870–872 | `storage.DecodeImage` | major/minor 1/0 | Unsupported version rejected (Storage-implementation l.152) The payload hash in a catalog written by a store-3.0 node is the block-tree digest (`storage.PayloadDigest`); an old peer refuses such a baseline with `IO: immutable payload hash`, which fails closed. |
| S17 | Storage local checkpoint `manifest.json` (`HOMELABFS-MANIFEST`) | Storage-implementation "Immutable publication primitives" | none since p55 (writer and reader removed); `compat/inventory` classifies it for a reader with capability `V1` | major/minor 1/0 | `storage.Open` ignores the file and leaves it unchanged |
| S18 | Storage `CURRENT` (`HOMELABFS-CURRENT`) | As S17 | As S17 | major 1 | As S17 |
| S19 | Checkpoint-root `manifest-<uuid>.json`, `baseline-<uuid>.hfb`, `CURRENT` | Checkpoints "Scoped v1 local implementation" | none since p55 (package removed; nothing but its tests ever wrote such a root); `compat/inventory` as for S17 | version 1 | Never opened; the inventory reports the version |
| S20 | E2 checkpoint `manifest.hfs` (kind 10) and `HFS2PTR` CURRENT / control pointer | Emergency-format l.874–883 | none yet | — (reserved) | Snapshot/archive tools never decode an old JSON manifest by guessing (l.882–883) |
| S21 | E2 migration record (kind 20) and publication vector | Emergency-format l.884–889 | none yet | — (reserved) | Partial fan-out keeps both units gated (l.888–889) |
| S22 | Admin protocol 1 (JSON `version`) | Administration l.54–59 | `internal/admin` server | version 1 | Request refused (l.57–59) |
| S23 | Admin normal observation `version:3` | Normal-format l.390–394; Administration l.12 | codec only | 3 | Not emitted or accepted by the admin 1.0 server (Administration l.12) |
| S24 | Coordination `Policy` format 1 | Coordination l.63–69; code `coord/policy.go:13` | `coord` client | format 1 | `unsupported policy format`; malformed stored fields fail closed (l.68–69) |
| S25 | Coordination grant, attempt, reservation, activation (format 1) | Coordination l.142–144; code `coord/client.go:248`, `coord/closure.go:203, 226` | `coord` client | format 1 | Value refused |
| S26 | Static cluster config `format_version` 1 | Static-cluster l.12, l.24–31; code `cluster/config.go:80` | `cluster.Load` | 1 | `unsupported static cluster format` (l.27) |
| S27 | Control binding `cluster.json` (version 1; 2: phase slots may be in the journals) and incarnation file (version 1) | Static-cluster l.118–122; code `cluster/binding.go`, `cluster/lifetime.go` | `cluster.Start` | 1 (`cluster.json` also 2), matching cluster and node | Corrupt or foreign binding refused and preserved; an unfinished one of a first start is finished (Static-cluster, task 7d5) |
| S28 | Coordination `PolicyV2` format 2 (EM20) | Coordination "Policy format 2 (EM20 addendum)"; code `coord/policy_v2.go` | `coord.DecodePolicyV2` (not yet read by the client) | format 2 | Value refused: `unsupported policy format`, or an earlier strict-decode or canonical-JSON error for format-1 bytes; the format-1 reader refuses format-2 bytes and the reverse |
| S29 | Static cluster config `format_version` 2 (EM20) | Static-cluster "Configuration version 2"; code `cluster/config_v2.go` | `cluster.JSONFileV2.LoadV2` (not loaded at start) | 2 | `unsupported static cluster format`; a `volumes` key is an unknown field |
| S30 | What a node keeps beside its journal for a takeover, a set, a rollback or transactions: records that begin with `HFS` and a mark. JSON and other text beside them is left to its owner | The spec of each; the list is `keptHeads` and `keptMarks` in `compat/inventory/kept.go` | The store of each; before it the [gate](#the-gate-beside-a-takeover) | The heads in that list | Unknown head or version: the gate refuses the start, file preserved |

Version numbering across families is disjoint by magic, not by number: v1
journal (major 1), E2 (major 2) and normal3 (major 3) share no reader. The
transport envelope reuses the same numbers for its protocol major: 1.0 for the
live greeting, 2.0 reserved for E2 (Emergency-format l.13), 3.0 for normal3
(Transport l.187).

## Where negotiation happens (gap G7)

*Decided 2026-12-13 under the owner's delegation; the owner may override.*

1. **One listener, one Endpoint.** A node keeps one exact-address listener per
   admitted replication address (Transport l.26–33). No family gets its own
   listener or port. Checks run in this order for every family:
   (a) before any version field is read, except the envelope's protocol
   major and minor, which may be read first to select the family: the
   exact numeric address against
   the claimed node (Transport l.26–36), the `HFST` envelope's mandatory
   node, incarnation, connection and correlation identities (Transport
   l.71–76, l.86–91) and the incarnation pin (l.44–46); the `HFST` header
   has no version-specific field other than the protocol major and minor
   (l.65–66) and no registry revision;
   (b) then, from the family's HELLO body: its version fields first, then the
   cluster UUID and registry revision (Transport l.35–37). The 1.0 decoder
   rejects the journal version before it reads the revision
   (`handshake.go:56–61`); the normal3 HELLO carries both in its leading
   48-byte layout (Transport l.200–203). The `HFSWIRE2` Hello has a cluster
   field but no registry revision (Emergency-format l.811–814), so E2
   carries both as rule 2 states.
   This order is a change from today's 1.0 Endpoint, whose `Decode` checks
   the protocol major and minor (`codec.go:92`) before `checkHello` runs the
   address, identity and pin checks (`session.go:35`, `session.go:132–154`).
   The order matters for classification: a peer at a wrong address that
   sends protocol 9 is recorded as an address refusal under this rule, but
   as an unsupported version today. EW2 applies the new order when the gate is enabled.
2. **The dialer's first HELLO selects the family.** The `HFST` envelope's
   protocol major on the dialer's first HELLO (Transport l.65) picks exactly
   one family for the whole connection: 1 selects the 1.0 greeting (S10), 3
   selects the normal3 runtime HELLO (S12), 2 selects E2. For E2 the HELLO is
   an `HFST` protocol 2.0 control-class frame whose body is the 48-byte HELLO
   layout of Transport l.103–114 with journal major 2 and minor 0 (minor 1
   for a 2.1 Hello, [EM08 decision 2](#em08-implementation-decisions)) (registry
   revision, limits, cluster UUID), followed by the exact `HFSWIRE2` Hello
   bytes (Emergency-format l.811–814). This mirrors the normal3 runtime HELLO
   (48-byte layout followed by the `HFSNCAP` descriptor, Transport
   l.200–203). The Hello's `cluster` must equal the layout's cluster UUID; a
   mismatch refuses the HELLO. As for normal3 (Transport l.203), the limits
   must admit this variable-length E2 HELLO: 144 header bytes, the 48-byte
   layout and the whole `HFSWIRE2` Hello. Each later E2 message (`length ||
   kind || reserved || body`, l.818–819) is the body of an `HFST` 2.0 frame. The E2
   bytes stay byte-exact; the envelope only carries them under the
   authenticated transport, as l.814–815 require. EM08 owns the codec.
   *Options considered:* (i) the 48-byte prefix above (chosen: one decoder
   shape for all three families, and revision, limits and cluster are
   compared by the same code); (ii) a revision-only prefix (smaller, but a
   third body shape and the limits would have no carrier); (iii) leave the
   carrier to EM01/EM08 (keeps the E2 revision check without a mechanism,
   which round 1 of review rejected). EM01 may still change the Hello
   contents when it composes E2 with normal3; the prefix rule stays.

   *E2 message cap.* The two size fields measure different things. The
   layout's message limit (body offset 12, Transport l.110) caps the whole
   `HFST` frame including its 144-byte header (Transport l.63, l.93–94).
   The Hello's `maximum_message` (1..8,388,608, Emergency-format l.814)
   caps an E2 message's `length`, which counts kind, reserved and body but
   not its own 4 bytes (l.819). An E2 message of `length` L therefore needs
   an `HFST` frame of L + 148 bytes. So:
   - a Hello whose `maximum_message` + 148 exceeds its own layout's message
     limit is refused (the sender's own figures are inconsistent);
   - after HELLO_OK, where the acceptor lowers the limits componentwise
     (Transport l.118), the effective E2 cap of the session is
     E = min(dialer `maximum_message`, acceptor `maximum_message`,
     negotiated message limit − 148). If E < 1 the session is refused;
   - neither side sends an E2 message whose `length` exceeds E, and a
     received E2 message above E closes the session as a protocol error
     (it is never split, since E2 defines no fragmentation, l.832).
   Example: both layouts at 8,388,608 and both Hellos at 8,388,608 are
   refused by the first check, because a maximum-size message would need an
   8,388,756-byte frame. Layouts at 8,388,756 (below the 16 MiB absolute
   cap, Transport l.94) with Hellos at 8,388,608 pass, and E = 8,388,608.
   *Options considered:* (i) the local check plus the post-HELLO_OK cap
   (chosen: the local check catches a misconfigured sender at its own HELLO,
   and the cap covers the componentwise lowering, which no per-Hello check
   can see); (ii) only the post-HELLO_OK cap (works, but a peer may then
   advertise a `maximum_message` it could never carry); (iii) redefine
   `maximum_message` as the frame size (changes the E2 byte meaning, which
   this document may not do).
3. **Exact match, never highest-common.** The acceptor answers only in the
   family it was asked for, and only when its own descriptor for that family
   matches exactly: the 1.0 greeting compares journal major/minor
   (`handshake.go:55–58`), normal3 compares the whole 24-byte `HFSNCAP`
   (Normal-format l.368–373), E2 compares major, minor and features
   (Emergency-format l.814). No minor or feature is dropped to make two
   peers agree.
4. **No fallback, no retry downward.** A refused HELLO closes the connection
   with no session. No pre-session message carries a reason: Transport
   defines no body or code for ERROR (tag 18, l.80–84), and adding one would
   change the 1.0 wire and its goldens. So only the side that read the
   offending version classifies it: the acceptor classifies a dialer's HELLO
   as `UNSUPPORTED_VERSION` with the found version; the dialer classifies
   the acceptor's HELLO (or HELLO_OK) the same way when the dialer rejects
   it; the acceptor's HELLO carries its versions (Transport l.116–117). A dialer
   whose connection the acceptor closed sees only `REFUSED` (no session,
   cause unknown), which it cannot tell apart from an address, registry,
   identity or network failure. In both cases the dialer does not redial in
   another family. *Options considered:* (i) the split above (chosen: no
   wire change, and the acceptor's classification is the evidence); (ii) a
   pre-session ERROR with a version code, owned by EM08 (gives the dialer a
   reason, but changes the 1.0 and normal3 handshakes and tells a
   peer whose registry revision is not yet checked which versions the
   acceptor reads). E2 may
   still return status code 5 (Emergency-format l.827) once its session
   exists; that is a post-HELLO status, not a handshake refusal. The caller picks the family from
   the recorded version of the unit the session serves (its installed
   authority and the inventory below), never by trial dialing.
5. **No in-place change.** A session never changes family or capability after
   its HELLO. A recovery-only E2 session never becomes a normal session
   (Emergency-format l.817–818); a 1.0 session never upgrades to 3.0.
   Changing family means a new connection and a new session UUID.
6. **One family per unit per peer pair.** For one recovery unit, every
   session between two peers uses that unit's family. A node that serves an untouched
   v1 unit and a separate normal3 unit holds separate sessions for each.

## EM08 implementation decisions

*Decided 2026-12-13 under the owner's delegation; the owner may override.*
Each closes a question that the rules above and Emergency-format leave open.

1. **Descriptor forms.** `internal/compat` negotiates on the version part
   only: the 1.0 greeting's journal major||minor (4 bytes), the whole 24-byte
   `HFSNCAP`, and the `HFSWIRE2` Hello's first 20 bytes
   (magic||major||minor||features). The peer's bytes are parsed in the family
   the session already selected (rule 2); bytes of another family are
   `CORRUPT`, never reinterpreted. Every other refusal (disjoint family,
   unknown major, unknown feature bit, older minor = downgrade, newer minor,
   feature mismatch) is `UNSUPPORTED_VERSION` and names both descriptors.
   The rest of the Hello (cluster, launch, control, grant, mode, limits) is
   checked by the transport codec, and its authorization stays with the
   caller (Emergency-format l.814–815).
2. **2.1 greeting layout minor.** Rule 2 above was written before EM01 added
   2.1. The 48-byte layout's journal minor equals the Hello's minor: 2.0 for a
   2.0 Hello, 2.1 for a 2.1 Hello (journal frames are 2.1 too, D1). A layout
   minor that differs from the Hello's is refused. *Options:* (i) keep minor 0
   for both (one constant, but a 2.1 session would announce journal 2.0);
   (ii) chosen, because the layout then states the session's journal version
   exactly, as the 1.0 and normal3 layouts do.
3. **Hello `mode`.** The values are the payload modes: 1 NORMAL, 2
   EMERGENCY; others are invalid. A 2.1 Hello must be mode 2, because 2.1 has
   no normal-mode E2 frames (D5) and normal3 traffic uses the normal3 family.
4. **Transferred blobs (messages 1 and 2).** The codec checks only the exact
   family magic and version prefix; the strict decoder runs at the receiver.
   Under 2.0, message 1 carries `HFSJREC` 1.0 or 2.0 and message 2 `HFS2OBJ`
   2.0. Under 2.1, message 1 carries `HFSJREC` 2.1 or `HFSNREC` major 3 (its
   minor is per kind, so the normal3 decoder checks it) and message 2
   `HFS2OBJ` 2.1 or `HFSNOBJ` 3.0. A unit is either 2.0 or 2.1 (D1), so no
   blob of the other minor is accepted. Likewise the codec checks
   `T(TerminalResult)` for shape only (enum ranges, nonzero identities, set
   order); the status-dependent rules of Journal-format l.291–294 and the
   owner-stream requirement on a decision ref (Journal-format l.158–160)
   stay with the receiver's semantic validation.
5. **Status requests.** Codes 0–4 classify one request and require
   `request`; codes 5–8 may omit it. Code 0 requires `result`, every other
   code omits it (Emergency-format l.829), and `excluded` requires
   `historical`.
6. **Sets in messages.** `RecordRef`, `ObjectRef` and `NormalObjectRef`
   arrays, `Vector`s and `conflicts` must be sorted and unique by their spec
   keys (l.40–44, D2; Journal-format "Shared schemas"); a duplicate key is
   refused. `RequestID2` tag 3 and `RecordRef` encoding 3 exist only under
   2.1; encoding 1 only under 2.0 (D1).
7. **Session binding.** `compat.Binder` binds the exact descriptor to one
   session UUID for one (peer, incarnation). Identical renegotiation of a
   bound session is idempotent; any other change is refused (rule 5). A new
   incarnation of a node drops every binding of the old one and the old
   incarnation can never bind again. Bindings plus retired incarnations are
   capped at 4096; the retired set never shrinks, so a process that sees
   about 4096 peer restarts fails closed with a binding-limit error until
   process restart. Safe pruning remains open. The gated Endpoint calls
   `Forget` on disconnect, `Revoke`, registry replacement and
   `ExpectIncarnation`.
8. **One `NormalObjectRef` type.** The transport codec uses
   `internal/journal/emergency`'s `NormalObjectRef` and its bounds (kind 1
   or 2, complete length above 28 and at most `record.MaxFrame`), so the
   message codec and the object codec cannot disagree. The transport's own
   `RecordRef2` and `RequestID2` encode the same bytes as the emergency
   package's (cross-checked in review round 1); folding them into one type
   is a follow-up.

The HFST 2.x envelope (an E2 message as an `HFST` 2.0 frame body) and its
dispatch by protocol major stay with EW2: they change the live Endpoint.

## EM09 implementation decisions

*Decided 2026-12-13 under the owner's delegation; the owner may override.*
Each closes a question the surface table and [Refusal
outcomes](#refusal-outcomes) leave open for the inventory.

1. **Read-only by construction.** `inventory.Walk` takes an `io/fs.FS`, which
   has no write, rename, truncate or delete method, so it can only open files
   for reading. It follows no symlink: any entry that is neither a directory
   nor a regular file is `CORRUPT` and never opened. It reports only version
   markers; payloads, staging files and unknown names outside the journal
   paths are not markers and are not reported. A root with no marker is not
   `SUPPORTED` (nothing can open). Reads are bounded: 4 KiB for store
   markers, CURRENT and control bindings; 16 MiB for catalogs and storage
   manifests; 4 MiB for `manifest.hfs`; 2 MiB for checkpoint-root
   `manifest-<uuid>.json`; 10 leading bytes for a file below `origin-v3/`
   before it is dispatched; one frame of at most `record.MaxFrame` at a time;
   a segment of at most `record.MaxSegment`. A larger marker is `CORRUPT`.
   It is a version gate, not the full reader: JSON CURRENT pointers are
   checked by magic and major only (a minor field and the target's identity,
   length and hash were the full readers' part, removed by p55), and a storage
   manifest by magic, version and volume.
2. **Path selects the family; one family per file.** A file below
   `segments/` is a v1 segment (S2), below `segments/v2/` an E2 segment (S8),
   below `origin-v3/` or its `replica-v3/` mirror a normal3 frame file or
   private marker (S6, S7). Every
   frame in the file must be of the path's family; a frame of another known
   family is `CORRUPT` (Emergency-format l.130: one version per segment). The
   scan stops at the first refused frame and reads nothing after it
   (Journal-format l.143–148). A torn final frame inside a stream file is
   `CORRUPT`, as the outcomes table says: segment recovery owns torn tails,
   so EW2 requires recovery to have finished before the inventory. That recovery moves an
   origin tail into `origin-v3/torn-evidence/…/s<seq>.<sha>.partial`
   (`segment.TornEvidencePath`) and keeps it, so a file below
   `torn-evidence/` is preserved evidence, torn by definition: it is checked
   only by its leading bytes (a prefix of the `HFSNREC` magic and, when ten
   bytes are present, major 3) and its path identity, never decoded, and is
   `SUPPORTED` for a normal3 reader (surface `S6-torn` in the report). An
   empty file or another magic there is `CORRUPT`, another major
   `UNSUPPORTED_VERSION`. Below `origin-v3/divergent-evidence/` the
   divergent-suffix quarantine keeps two kinds of file: complete frames
   renamed unchanged, classified as frame files (a torn one is `CORRUPT`),
   and the stream's torn final frame, moved unchanged as
   `s<seq>.<sha>.partial` (`segment.SuffixTornEvidencePath`), which gets the
   torn-evidence rule above (corrected in EM09 review round 2). *Options:* (i) chosen; (ii) report a torn
   tail as `SUPPORTED` with a flag (a fifth state the outcomes table does not
   have); (iii) skip the evidence trees (an unread file would then never be
   classified, which rule 1 of the surface table forbids).
3. **Capability-gated dispatch.** Each frame or object goes only to the
   strict decoder of the family its magic and major select, and only when the
   reader has that capability: `HFSJREC` 1.0 to `record.Decode`, `HFSNREC`
   3.x to `record.DecodeNormal` (so the per-kind minor rule of S3 applies),
   `HFSNOBJ` to the normal3 object decoders. An E2 reader therefore decodes v1
   only through the v1 decoder, and an E2 reader without the v1 capability
   refuses v1 bytes instead of reading them. `HFSJREC` with a major other than
   1 or 2 is `UNSUPPORTED_VERSION`; an unknown magic is `CORRUPT`.
4. **E2 depth until EM05.** No E2 journal decoder is on `main`, so an
   E2-capable reader checks an `HFSJREC` 2.0/2.1 frame at the envelope level
   the v1 framing fixes (Emergency-format l.123–124: header length 144, zero
   flags, lengths, CRC32C); any other 2.x minor is `UNSUPPORTED_VERSION`.
   `HFS2OBJ` 2.0 goes through `emergency.DecodeObject`, 2.1 through the same
   envelope checks; `manifest.hfs` must be kind 10; an `HFS2PTR` CURRENT goes
   through `emergency.DecodePointer` with target kind 19 (l.874–881), except
   one below a `control/` path component, which is the host control pointer
   and must name kind 4 (l.881). A store
   marker or catalog with major/minor 2/0 (l.866–873) is `SUPPORTED` only for
   an E2 reader; 2.1 and every other version are `UNSUPPORTED_VERSION`. A
   storage `manifest.json` has no E2 form (l.874). EM05 replaces the envelope
   check with its strict frame decoder.
5. **Identity.** `FOREIGN` comes from a store marker's `volume_uuid`, a
   storage manifest's `volume_uuid`, a `cluster.json` or incarnation file's
   cluster or node, and from path components: `segments/[v2/]<volume>/…` and
   `origin-v3/[torn-evidence/|divergent-evidence/]<cluster>/<volume>/…`. A
   zero configured identity is not compared. The data and journal markers of
   one store must agree on version and identity (Backing-store l.176); when
   both are `SUPPORTED` but disagree, the journal marker is `CORRUPT`.
6. **Private normal3 markers by magic.** `HFSNSEAL`, `HFSNEXA`, `HFSNANCH`
   (the origin anchor `a<index>.anchor` written by OriginSource resync and
   retention trim), `HFSNRCLM`,
   `HFSNSTGI`, `HFSNSTGD`, `HFSNROOT`, `HFSNPRM` and `HFSNPRC` below
   `origin-v3/` are classified by magic only: `SUPPORTED` for a normal3
   reader, `UNSUPPORTED_VERSION` otherwise. Their owners (retention, receiver,
   promise store) validate their version-1 layouts, as S7 states.
7. **M03 sim shape.** The E2 "test-double codecs" of Simulation M03 are the
   envelope-level checks of decision 4. Installed binaries and durable bars
   live in a registry file outside every pool, replaced by write then rename;
   a crash before the rename leaves no bar. A crash restarts each node on its
   installed binary, so while an install is pending only the classification,
   not the open decision, must match after the crash. Runs 5 and 6 inject
   their marker before the step and rehash the pools; the M03 hash check then
   covers every step after the injection. Run 6's major-2 store marker is read
   by N1 (no E2), because an E2 reader accepts 2.0 (decision 4); its kind-19
   frame labelled 3.0 is a kind-1 golden relabelled, since no kind-19 golden
   exists.

## EW2 version gate

`replication-serve --version-gate` is off by default. It checks an existing,
quiescent normal unit on each start where the flag is supplied. It cannot
initialize a unit. The control directory must already have a cluster binding
and a private `normal-journal` directory. Emergency service and
ordered launches are refused with the flag. A volume that can be taken over is
looked at [in another way](#the-gate-beside-a-takeover) since 2027-01-01.

1. Before opening the grant client or journal, the daemon walks the control
   directory with EM09. It repeats the walk under the node lifetime lock
   before writing any binding or incarnation. Both must pass. The reader
   compares the admitted cluster, configured node and volume. Only S27
   control bindings and S6/S7 normal journals (including replicas and
   preserved evidence) are accepted. A `closure-v3` tree is unsupported. The daemon checks the journal path
   prefix against the unit even for private markers. Each complete normal
   frame must match its full stream directory, including the origin node
   (local for originals, remote for replicas). Either refusal ends
   startup before listening. Neither pass repairs data. An unrecovered
   torn stream, unreadable entry or unsupported marker stops this start.
2. EM09 examines version markers only. Unknown names outside its journal
   trees do not identify a format. The owners still validate private
   layouts, the authority and the rest of the journal. This gate does not
   inspect a separate local volume or prove a complete upgrade inventory.
3. `transport.Config.VersionGate` checks the greeting at each exchange
   and binds the exact descriptor to the confirmed control session through
   `compat.Binder`. Legacy endpoints use 1.0, normal endpoints use 3.0
   with the installed runtime capability. As before, normal live and bulk
   connections use 1.0 for their handshake only, then adopt their bound
   control session's protocol. E2 stays reserved. The reading daemon logs
   a classified version refusal locally. The peer gets no new reply.
   Session end forgets the binding. READY and serving checks still apply.

The flag sets no persistent downgrade bar. Keep the existing whole-unit
upgrade and downgrade rules. This change does not authorize mixed versions,
write a new format or implement lab row M03.

### The gate beside a takeover

*Decided 2027-01-01 under the owner's delegation; the owner may override.* `m15`, for [the upgrade of three nodes](../Upgrade.md). With
`all_origin_takeover` the control directory has many more records (S30), so the two looks of point 1 are `inventoryTakeover`:

- **Every name** in the control directory and in `normal-journal` has to be one that this build writes, also with `.tmp` behind it, or a file that the configuration names. Any other is
  `UNSUPPORTED_VERSION`: it may be a store of a later build, which would go on without what it says. Below these two levels each file is looked at, not each name.
- **Every file** is read by S6, S7, S27 or S30, also the authority and the files beside it if they lie elsewhere. Skipped are a dead socket, an unfinished `.tmp`, the content of files under
  `transactions/starts/parts/`, whose digests stand elsewhere, a visible `.zfs`, and the other files that the configuration names: they can be keys, so none is opened.
- **What a stop without a warning leaves is supported** (`inventory.Reader.TakesCutEnd`), as [the start deals with it](Takeover/13-building-the-messages.md#an-end-that-was-never-written): a file that ends within its first frame, a file that ends before its version,
  a record of a start without its end, and what a start set aside, also empty or damaged. A torn end there still has to be of this major, as a takeover report reads it again. Without these keys all is as in point 1. A frame that is whole and wrong is refused in both, and by its place a file of another volume too.
- **A new kind of file** needs its mark in `keptHeads` or `keptMarks`, else the gate refuses healthy disks. `TestEveryMarkIsKnown` reads the source and says which is missing.
- **Sessions are not gated** (`transport.Config.VersionGate` stays off). The greeting compares the capability exactly anyway, and the takeover session has its own (S11).
- **The first start,** which forms the cluster, and each start with ordered launches is refused as before.

## Per-connection readiness binding

*Decided 2026-12-13 under the owner's delegation; the owner may override.*

- A negotiated version binds to one (authenticated peer identity, peer
  incarnation, session UUID) triple, the arguments of
  `Negotiator.Negotiate` (`endpoint.go:37–40`). It grants no readiness and
  imports no predecessor state (`endpoint.go:32–36`).
- Readiness binds the negotiated bytes: in normal3 `SessionManifest` repeats
  the exact `HFSNCAP` bytes and READY binds them (Transport l.197); stream
  traffic other than manifests, READY and historical forwarding needs both
  READYs on the current session (Transport l.233–235). In E2 the Hello's
  `control` and `grant` refs are authorized before any recovery transfer
  (Emergency-format l.814–816), and readiness is role-limited:
  `RecoveryReady` never implies `ServingReady` (l.844–846).
- Any session end clears the binding: disconnect, `Revoke` and registry
  replacement (Transport l.159–162) and `ExpectIncarnation` (l.47–49) close
  sessions, and the next session negotiates from nothing. A new incarnation never inherits a
  negotiated capability or readiness (Emergency-format l.846–847).
- The negotiated family must equal the family of the unit the session serves.
  A frame whose version differs from the session's family is a protocol
  error that closes the session; it is not decoded with another reader.

## Source-version import validators

*Decided 2026-12-13 under the owner's delegation; the owner may override.*

A unit of one version may reference history written in an older version only
through an import validator for that exact (source, target) pair. Every
validator:

1. decodes the original bytes with the strict **source** decoder only; a
   newer decoder never supplies defaults to older bytes (Emergency-format
   l.17–18);
2. binds the exact original bytes by length and SHA-256 in the target ref and
   keeps the original creator identity (Emergency-format l.863–865; Emergency
   l.502–503);
3. never re-encodes, renumbers or rewrites the source bytes, and stores them
   unchanged (Journal-format l.8–10);
4. runs only inside a whole-unit migration (below), never on demand at read
   time.

| Source → target | Validator | Status |
|---|---|---|
| v1 → E2 | v1 frames as immutable NORMAL `RecordRef` (`FrameRefV1`) | Defined (Emergency-format l.55–80, l.863–865); unimplemented |
| normal3 → E2 | normal3 ref, authority tag and cut inside E2 | **Reserved for EM01** (gaps G1, G3) |
| v1 → normal3 | none | Refused: no silent legacy lift (Normal-format l.12–14) |
| E2 → normal3, E2 → v1, normal3 → v1 | none | Refused: no downgrade (below) |

A pair without a validator is `UNSUPPORTED_VERSION`.

## Whole-unit upgrade

The unit of upgrade is the whole recovery unit: its full dependency closure
and every reader that can touch it. Emergency-format l.849–889 is the
normative procedure for E2 (inventory, install on every reader, preserve the
old unit, build the new unit in a new private destination, write the new
markers and pointers, persist the migration vector, revalidate before any gate
opens); Emergency l.505–513 states the same requirement. This document adds:

- *Decided 2026-12-13 under the owner's delegation; the owner may override.*
  The same procedure applies to any future upgrade between families, not
  only to E2, until a later spec defines a narrower one. In particular a v1
  unit never becomes a normal3 unit by any step short of this procedure, and
  no such procedure is defined today.
- Before a unit opens, its readers are inventoried by surface (the table
  above). Every reader that can touch the unit must accept the unit's version
  of every surface it reads, or be durably barred (Emergency-format
  l.855–858). Codec capability alone is not a fence (l.858).
- Rolling installation of newer binaries is allowed while every unit they
  touch stays at its old version and the new capability stays unpublished
  (Emergency-format l.895–897). Installing a binary never upgrades a unit.
- Cold start checks every marker, pointer and migration vector before network
  acceptance, client APIs or mount publication (Emergency-format l.836–842).

## Downgrade refusal

There is no downgrade (Emergency-format l.891–892; Normal-format l.14). After a
unit is written in a newer version, an older reader reports
`UNSUPPORTED_VERSION`, and a newer reader never writes the older version
into that unit. Restoring an older binary over a newer unit leaves the unit
closed. Rolling a unit back means restoring the preserved old unit from its
separate destination (Emergency-format l.859–862), under its own approval; the
newer unit is kept, not deleted.

**For the runbook of an upgrade:** a newer build that keeps its takeover answers in a directory of its own
(`participant-v2` and later) bars the way back as soon as it was **started once**, also if it never answered. The
older build then refuses the store by name, and only the newer build may be started on that node
([why](Takeover/07-rc09-rc12-rc01-promise-store.md#stored-answers-and-record-codecs-t5)). Never remove the directory to get back.
The same holds for a node that was started once with transactions (no daemon can yet): its `cluster.json` has version 2, and an
older build says that the directory "belongs to another cluster/node" ([Static cluster](Static-cluster.md)).

## Foreign identity

A marker, binding or frame that names a cluster, node or volume other than the
one the reader was configured for is refused like an unsupported version and
preserved:

- store marker `volume_uuid` and `root_object_id` must equal the configured
  volume and root (Backing-store l.173–176; `storage/format.go:94–97`);
- `cluster.json` and incarnation files must name this cluster and node
  (Static-cluster l.118–120);
- a normal3 frame's `OriginStream` carries cluster and volume (Normal-format
  l.73–76) and must match the stream it is read from;
- the transport compares cluster UUID and registry revision on every
  connection (Transport l.35–37), and the E2 Hello carries `cluster`
  (Emergency-format l.812).

## Refusal outcomes

*Decided 2026-12-13 under the owner's delegation; the owner may override.*
Every reader and the EM09 inventory classify each surface as exactly one of:

| Outcome | Meaning | Action |
|---|---|---|
| `SUPPORTED` | Magic, version, identity and checksum all accepted | Continue to full validation |
| `UNSUPPORTED_VERSION` | Known magic, version or feature this reader does not accept, including newer minors | Stop before replay, serving or acceptance |
| `FOREIGN` | Supported version naming another cluster, node or volume | Stop before replay, serving or acceptance |
| `CORRUPT` | Unknown magic, bad checksum, malformed or torn bytes | Stop before replay, serving or acceptance |

None of the three refusals rewrites, formats, skips, truncates, renames or
deletes state (Emergency-format l.892–894; Integration-tests M03). The refusal
names the surface, the path and the found version, so an operator can tell
which upgrade is missing. On the wire, `UNSUPPORTED_VERSION` is the E2
status code 5 (Emergency-format l.827) and the client-facing error of
Emergency-format l.610. On a handshake it is recorded only by the side that
read the version (G7 rule 4); the other side sees a closed connection with
no session and records `REFUSED`, which is a transport observation, not a
fifth outcome.

## Verification

EM08 (done): a table test of descriptor pairs (equal, disjoint, feature
mismatch, downgrade attempt, unknown major) in `internal/compat`, a
session-binding test over the `Negotiator` seam
(`transport/negotiate_test.go`), and E2 Hello, greeting and message goldens
from an independent generator (`transport/testdata/emergency/gen.py`),
negatives and fuzz. EM09 (done): the read-only inventory
(`internal/compat/inventory`) over the on-disk surfaces S2, S6–S8, S14, S16–S20
and S27, with a SHA-256 check of every tree before and after each walk; the
cross-version golden matrix (`golden_matrix_test.go`: v1 rejects normal3 and
E2, normal3 rejects v1 and E2, E2 reads v1 only through the v1 decoder, every
fixture file hashed before and after); and sim M03 runs 1–7
(`internal/compat/simtest`). The wire surfaces S10–S13 are covered by EM08 and
the M03 negotiation run; S1, S3–S5 are covered through the frames they label;
S15 and S21–S26 have no on-disk marker in a store root and stay with their
readers. EW2 has unit tests for the gated Endpoint, the lifetime lock and
the daemon startup inventory. Still open are E2 dispatch and lab row M03
([Integration-tests](../Integration-tests.md) l.74).
