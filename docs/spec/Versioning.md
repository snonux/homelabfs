# Versioning and rolling-upgrade compatibility

Status: specification, task EM07 (`rr3` track of the emergency/membership
split), 2026-12-13, pre-zq3. **Unimplemented.** EM08 implements the
negotiation package and E2 message codecs; EM09 implements the read-only
on-disk inventory, the cross-version golden matrix and sim
[M03](Simulation.md#mixed-version-scenario-m03-em07); EW2 (post-zq3) wires them
into the live Endpoint and daemon start. Decisions in this document are marked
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
[Emergency-format](Emergency-format.md) l.878–881).

| # | Surface | Defined at | Reader | Accepts | Refusal |
|---|---|---|---|---|---|
| S1 | Journal v1 record (`HFSJREC`, 144-byte header) | Journal-format l.104–105 (major 1), l.143–148 | `internal/journal/record` v1 codec, `internal/journal/segment` | major 1, minor 0 only | Unsupported format: stop before replay/serving, preserve bytes, never scan past (l.143–148, l.906) |
| S2 | Journal v1 segment path `journal/segments/…` | Backing-store l.158–159 | v1 segment reader | v1 frames only | Unsupported version stays untouched (Journal-segments l.130) |
| S3 | Normal3 record (`HFSNREC` 3.x) | Normal-format l.57–70 (major 3, minor 0); per-kind minors in the kind registry l.115–137 and at l.317–332, l.638–648, l.717–719 | `record.DecodeNormal` (`normal_codec.go:195`, `normal_lifetime_validate.go:5–16`) | major 3 and exactly the one minor defined for the frame's kind (0 for kinds 1–13, 1 for 14, 15, 17, 18, 2 for 19, 32, 33); a later, earlier or mismatched minor is rejected, so a kind-1 frame labelled 3.1 and a kind-19 frame labelled 3.0 both fail | Stop decoding; v1 and E2 bytes rejected (Normal-format l.12–13, l.104–107) |
| S4 | Normal3 objects (`HFSNOBJ` 3.0 kind 1 authority, kind 2 closure checkpoint) | Normal-format l.109–113, l.691–696 | `record` normal object codec | 3.0 | Same as S3 |
| S5 | Normal3 control body (`HFSNCTL` 3.0) | Normal-format l.407–412 | `record.DecodeControl` | 3.0 | `HFSNREC` reader rejects `HFSNCTL` and the reverse (l.412–413) |
| S6 | Normal3 origin-source path `origin-v3/…` | Normal-format l.262–264 | `segment.OriginSource` | normal3 frames only | Unknown names refused by the anchored opener (Checkpoints l.312–313) |
| S7 | Normal3 private markers (`HFSNRCLM`, `HFSNSTGI`, `HFSNSTGD`, `HFSNROOT`, each version 1) | Checkpoints l.311–315, l.522–528 | `internal/retention`, `internal/replication/receiver` | version 1 | Fail closed, file preserved |
| S8 | E2 journal (`HFSJREC` major 2) and `/v2/` segment path | Emergency-format l.123–130 | none yet (EM01/`rw3`) | — (reserved) | A v1 reader rejects major 2 (Journal-format l.143); a normal3 reader rejects it (Normal-format l.12) |
| S9 | E2 object (`HFS2OBJ` 2.0) | Emergency-format l.29–35 | none yet | — (reserved) | Unknown versions/kinds/tags/features fail closed (Emergency-format l.28) |
| S10 | Transport envelope and greeting 1.0 (`HFST` protocol 1.0, HELLO journal 1.0) | Transport l.57–67, l.103–114; code `transport/handshake.go:43–64` | `transport.Endpoint` | protocol 1.0, journal 1.0 exactly | Connection fails before a session exists (Transport l.57–59; `handshake.go:57`) |
| S11 | Normal3 capability `HFSNCAP` (features 1 or 3) | Normal-format l.368–377; Transport l.193–197 | `transport` normal codec, `Negotiator` (`endpoint.go:32–40, 385–417`) | features 1 for the typed-frame seam, exactly 3 for tag 22 and the runtime HELLO | Any other value fails before stream traffic (Transport l.196) |
| S12 | Normal3 runtime HELLO (`HFST` protocol 3.0, 72-byte body, tag 22 CONTROL) | Transport l.187–207 | `transport` normal codec (no Endpoint sends it yet, l.13–14) | protocol 3.0, journal 3.0, `HFSNCAP` features 3 | 1.0 envelope with tag 22 rejected (l.191); 1.0 HELLO decoder rejects journal 3.0 (l.203–204) |
| S13 | E2 Hello (`HFSWIRE2` 2.0, feature 1 `emergency-2`) | Emergency-format l.13–18, l.798–803 | none yet (EM08) | — (reserved) | Peer without exact match gets status 5 unsupported version (l.814); a v1 peer never receives a v2 unit (l.803–804) |
| S14 | Store marker `format.json` (`HOMELABFS-STORE`) | Backing-store l.173–176 (major 1, minor 0); E2 major 2 at Emergency-format l.853–860 | `storage.Open` (`storage/format.go:85–98`) | exactly major 1, minor 0, matching role, volume and root | `fsapi.Invalid` mismatching marker; a v1 reader rejects major 2 before payloads (Emergency-format l.860) |
| S15 | Object identity `identity.json` (`HOMELABFS-OBJECT`) and allocation (`HOMELABFS-ALLOCATION`) | Backing-store l.177–178; Storage-implementation l.97–98 | `internal/storage` | major 1 | Conflicting descriptors are corruption, preserved (Backing-store l.179–180) |
| S16 | Catalog (`HOMELABFS-CATALOG`) | Storage-implementation l.148–154; E2 major 2 at Emergency-format l.857–859 | `storage.DecodeImage` | major/minor 1/0 | Unsupported version rejected (Storage-implementation l.152) |
| S17 | Storage local checkpoint `manifest.json` (`HOMELABFS-MANIFEST`) | Storage-implementation l.123–137; code `storage/publication.go:147, 406` | `storage.ReadCurrent` | major/minor 1/0 | Validation error; old checkpoints kept (l.135–136) |
| S18 | Storage `CURRENT` (`HOMELABFS-CURRENT`) | Storage-implementation l.127–133; code `storage/publication.go:269, 304` | `storage.ReadCurrent` | major 1 | Validation error, pointer not replaced |
| S19 | Checkpoint-root `manifest-<uuid>.json`, `baseline-<uuid>.hfb`, `CURRENT` | Checkpoints l.860–875; code `checkpoint/checkpoint.go:296, 365` | `internal/checkpoint` | version 1 | Corrupted CURRENT, manifest or baseline blocks reclamation (Checkpoints l.944–945) |
| S20 | E2 checkpoint `manifest.hfs` (kind 10) and `HFS2PTR` CURRENT / control pointer | Emergency-format l.861–870 | none yet | — (reserved) | Snapshot/archive tools never decode an old JSON manifest by guessing (l.869–870) |
| S21 | E2 migration record (kind 20) and publication vector | Emergency-format l.871–876 | none yet | — (reserved) | Partial fan-out keeps both units gated (l.875–876) |
| S22 | Admin protocol 1 (JSON `version`) | Administration l.54–59 | `internal/admin` server | version 1 | Request refused (l.57–59) |
| S23 | Admin normal observation `version:3` | Normal-format l.390–394; Administration l.12 | codec only | 3 | Not emitted or accepted by the admin 1.0 server (Administration l.12) |
| S24 | Coordination `Policy` format 1 | Coordination l.63–69; code `coord/policy.go:13` | `coord` client | format 1 | `unsupported policy format`; malformed stored fields fail closed (l.68–69) |
| S25 | Coordination grant, attempt, reservation, activation (format 1) | Coordination l.142–144; code `coord/client.go:248`, `coord/closure.go:203, 226` | `coord` client | format 1 | Value refused |
| S26 | Static cluster config `format_version` 1 | Static-cluster l.12, l.24–31; code `cluster/config.go:80` | `cluster.Load` | 1 | `unsupported static cluster format` (l.27) |
| S27 | Control binding `cluster.json` and incarnation file (version 1) | Static-cluster l.118–122; code `cluster/lifetime.go:97, 212` | `cluster.Start` | 1, matching cluster and node | Corrupt or foreign binding refused and preserved (l.119–120) |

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
   (a) before any version field is read: the exact numeric address against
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
   field but no registry revision (Emergency-format l.798–801), so E2
   carries both as rule 2 states.
2. **The dialer's first HELLO selects the family.** The `HFST` envelope's
   protocol major on the dialer's first HELLO (Transport l.65) picks exactly
   one family for the whole connection: 1 selects the 1.0 greeting (S10), 3
   selects the normal3 runtime HELLO (S12), 2 selects E2. For E2 the HELLO is
   an `HFST` protocol 2.0 control-class frame whose body is the 48-byte HELLO
   layout of Transport l.103–114 with journal major 2 and minor 0 (registry
   revision, limits, cluster UUID), followed by the exact `HFSWIRE2` Hello
   bytes (Emergency-format l.798–801). This mirrors the normal3 runtime HELLO
   (48-byte layout followed by the `HFSNCAP` descriptor, Transport
   l.200–203). The Hello's `cluster` must equal the layout's cluster UUID,
   and its `maximum_message` must not exceed the layout's message limit; a
   mismatch refuses the HELLO. Each later E2 message (`length || kind ||
   reserved || body`, l.805–806) is the body of an `HFST` 2.0 frame. The E2
   bytes stay byte-exact; the envelope only carries them under the
   authenticated transport, as l.801–802 require. EM08 owns the codec.
   *Options considered:* (i) the 48-byte prefix above (chosen: one decoder
   shape for all three families, and revision, limits and cluster are
   compared by the same code); (ii) a revision-only prefix (smaller, but a
   third body shape and the limits would have no carrier); (iii) leave the
   carrier to EM01/EM08 (keeps the E2 revision check without a mechanism,
   which round 1 of review rejected). EM01 may still change the Hello
   contents when it composes E2 with normal3; the prefix rule stays.
3. **Exact match, never highest-common.** The acceptor answers only in the
   family it was asked for, and only when its own descriptor for that family
   matches exactly: the 1.0 greeting compares journal major/minor
   (`handshake.go:55–58`), normal3 compares the whole 24-byte `HFSNCAP`
   (Normal-format l.368–373), E2 compares major, minor and features
   (Emergency-format l.801). No minor or feature is dropped to make two
   peers agree.
4. **No fallback, no retry downward.** A refused HELLO closes the connection
   with no session. No pre-session message carries a reason: Transport
   defines no body or code for ERROR (tag 18, l.80–84), and adding one would
   change the 1.0 wire and its goldens. So only the side that read the
   offending version classifies it: the acceptor classifies a dialer's HELLO
   as `UNSUPPORTED_VERSION` with the found version; the dialer classifies
   the acceptor's HELLO_OK the same way when the dialer rejects it. A dialer
   whose connection the acceptor closed sees only `REFUSED` (no session,
   cause unknown), which it cannot tell apart from an address, registry,
   identity or network failure. In both cases the dialer does not redial in
   another family. *Options considered:* (i) the split above (chosen: no
   wire change, and the acceptor's classification is the evidence); (ii) a
   pre-session ERROR with a version code, owned by EM08 (gives the dialer a
   reason, but changes the 1.0 and normal3 handshakes and tells a
   peer whose registry revision is not yet checked which versions the
   acceptor reads). E2 may
   still return status code 5 (Emergency-format l.814) once its session
   exists; that is a post-HELLO status, not a handshake refusal. The caller picks the family from
   the recorded version of the unit the session serves (its installed
   authority and the inventory below), never by trial dialing.
5. **No in-place change.** A session never changes family or capability after
   its HELLO. A recovery-only E2 session never becomes a normal session
   (Emergency-format l.804–805); a 1.0 session never upgrades to 3.0.
   Changing family means a new connection and a new session UUID.
6. **One family per unit per peer pair.** For one recovery unit, every
   session between two peers uses that unit's family. A node that serves an untouched
   v1 unit and a separate normal3 unit holds separate sessions for each.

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
  (Emergency-format l.801–803), and readiness is role-limited:
  `RecoveryReady` never implies `ServingReady` (l.831–833).
- Any session end clears the binding: disconnect, `Revoke` and registry
  replacement (Transport l.159–162) and `ExpectIncarnation` (l.47–49) close
  sessions, and the next session negotiates from nothing. A new incarnation never inherits a
  negotiated capability or readiness (Emergency-format l.833–834).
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
   keeps the original creator identity (Emergency-format l.850–852; Emergency
   l.502–503);
3. never re-encodes, renumbers or rewrites the source bytes, and stores them
   unchanged (Journal-format l.8–10);
4. runs only inside a whole-unit migration (below), never on demand at read
   time.

| Source → target | Validator | Status |
|---|---|---|
| v1 → E2 | v1 frames as immutable NORMAL `RecordRef` (`FrameRefV1`) | Defined (Emergency-format l.55–80, l.850–852); unimplemented |
| normal3 → E2 | normal3 ref, authority tag and cut inside E2 | **Reserved for EM01** (gaps G1, G3) |
| v1 → normal3 | none | Refused: no silent legacy lift (Normal-format l.12–14) |
| E2 → normal3, E2 → v1, normal3 → v1 | none | Refused: no downgrade (below) |

A pair without a validator is `UNSUPPORTED_VERSION`.

## Whole-unit upgrade

The unit of upgrade is the whole recovery unit: its full dependency closure
and every reader that can touch it. Emergency-format l.836–876 is the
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
  l.842–845). Codec capability alone is not a fence (l.845).
- Rolling installation of newer binaries is allowed while every unit they
  touch stays at its old version and the new capability stays unpublished
  (Emergency-format l.882–884). Installing a binary never upgrades a unit.
- Cold start checks every marker, pointer and migration vector before network
  acceptance, client APIs or mount publication (Emergency-format l.823–829).

## Downgrade refusal

There is no downgrade (Emergency-format l.878–879; Normal-format l.14). After a
unit is written in a newer version, an older reader reports
`UNSUPPORTED_VERSION`, and a newer reader never writes the older version
into that unit. Restoring an older binary over a newer unit leaves the unit
closed. Rolling a unit back means restoring the preserved old unit from its
separate destination (Emergency-format l.846–849), under its own approval; the
newer unit is kept, not deleted.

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
  (Emergency-format l.799).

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
deletes state (Emergency-format l.879–881; Integration-tests M03). The refusal
names the surface, the path and the found version, so an operator can tell
which upgrade is missing. On the wire, `UNSUPPORTED_VERSION` is the E2
status code 5 (Emergency-format l.814) and the client-facing error of
Emergency-format l.597. On a handshake it is recorded only by the side that
read the version (G7 rule 4); the other side sees a closed connection with
no session and records `REFUSED`, which is a transport observation, not a
fifth outcome.

## Verification

EM08: a table test of descriptor pairs (equal, disjoint, feature mismatch,
downgrade attempt, unknown major) and a session-binding test over the
`Negotiator` seam. EM09: the read-only inventory over every surface in the
table, the cross-version golden matrix (v1 rejects normal3 and E2, normal3
rejects v1 and E2, E2 reads v1 only through the v1 decoder) and sim M03. EW2
(post-zq3): the live Endpoint and daemon start, and lab row M03
([Integration-tests](../Integration-tests.md) l.74).
