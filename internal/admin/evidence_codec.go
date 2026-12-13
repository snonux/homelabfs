package admin

import (
	"bytes"
	"cmp"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"
)

// RC16: the Go type and canonical codec of the manual recovery evidence
// report (docs/spec/Takeover.md, "Manual recovery evidence report",
// schema homelabfs.recovery-evidence/1). It is representation only: no admin
// server operation emits it (serving it belongs to W2), building or reading
// it changes nothing, and its digest is what an accept-loss plan binds.
//
// Wire values are strings so the type stays independent of the record
// package: UUIDs lowercase hyphenated, hashes lowercase hex, unsigned 64-bit
// values decimal strings, and nil pointers for unknown values (JSON null).

// EvidenceSchema is the only accepted schema identifier.
const EvidenceSchema = "homelabfs.recovery-evidence/1"

// MaxRecoveryEvidence bounds the canonical bytes (4 MiB).
const MaxRecoveryEvidence = 4 << 20

// Report states.
const (
	EvidenceRecovering = "RECOVERING"
	EvidenceBlocked    = "BLOCKED"
)

var (
	evidenceWaitReasons = []string{"missing-report", "missing-source", "exclusion-unproven", "uncertain-result",
		"contradiction", "missing-dependency", "emergency-active", "registry-rollback"}
	evidenceReports      = []string{"COMPLETE", "SEALED_EMPTY", "EQUIVALENT", "MISSING", "UNKNOWN"}
	evidenceRoutes       = []string{"host-boot-succession", "guard-recorded-stop", "native-vm-stop-v1", "lifetime-exclusion", "none"}
	evidenceClasses      = []string{"staged", "decline", "pending", "result", "published", "replied", "unknown"}
	evidenceResults      = []string{"PENDING", "INDETERMINATE", "TERMINAL"}
	evidenceSlotChoices  = []string{"COMMIT", "DECLINE"}
	evidenceDependencies = []string{"transaction", "home", "anchor", "payload-base", "result"}
	evidencePins         = []string{"catch-up", "transfer", "home", "transaction", "result", "snapshot", "backup", "pitr", "checkpoint", "offline-replica"}
	evidenceUsable       = []string{"checkpoint", "source"}
)

// RecoveryEvidence is one report. Field order is irrelevant: the encoder
// sorts object keys bytewise.
type RecoveryEvidence struct {
	Schema          string                  `json:"schema"`
	Cluster         string                  `json:"cluster"`
	Closure         string                  `json:"closure"`
	Observer        EvidenceLaunch          `json:"observer"`
	ObservedAt      string                  `json:"observed_at"`
	State           string                  `json:"state"`
	WaitReason      string                  `json:"wait_reason"`
	Authorities     []EvidenceAuthority     `json:"authorities"`
	Promise         *EvidencePromise        `json:"promise"`
	Issued          []EvidenceIssued        `json:"issued"`
	Selected        []EvidenceSelected      `json:"selected"`
	Origins         []EvidenceOrigin        `json:"origins"`
	Sources         []EvidenceSource        `json:"sources"`
	Exclusions      []EvidenceExclusion     `json:"exclusions"`
	Slots           []EvidenceSlot          `json:"slots"`
	UnknownOutcomes bool                    `json:"unknown_outcomes"`
	Contradictions  []EvidenceContradiction `json:"contradictions"`
	Dependencies    []EvidenceDependency    `json:"dependencies"`
	Pins            []EvidencePin           `json:"pins"`
	Usable          []EvidenceUsable        `json:"usable"`
	Choices         []EvidenceChoice        `json:"choices"`
}

// EvidenceLaunch is a record.Launch.
type EvidenceLaunch struct {
	Node        string `json:"node"`
	Incarnation string `json:"incarnation"`
}

// EvidenceStream carries every record.OriginStream field.
type EvidenceStream struct {
	Cluster       string `json:"cluster"`
	Volume        string `json:"volume"`
	Generation    string `json:"generation"`
	Configuration string `json:"configuration"`
	Epoch         string `json:"epoch"`
	Origin        string `json:"origin"`
	Journal       string `json:"journal"`
}

// EvidenceRef is a record.NormalRef.
type EvidenceRef struct {
	Stream   EvidenceStream `json:"stream"`
	Sequence string         `json:"sequence"`
	Creator  EvidenceLaunch `json:"creator"`
	Kind     uint16         `json:"kind"`
	SHA256   string         `json:"sha256"`
}

// EvidenceAuthority is one predecessor authority.
type EvidenceAuthority struct {
	Hash               string           `json:"hash"`
	RecoveryGeneration string           `json:"recovery_generation"`
	RegistryRevision   string           `json:"registry_revision"`
	Admitted           []string         `json:"admitted"`
	Volumes            []EvidenceVolume `json:"volumes"`
	Sequencer          EvidenceLaunch   `json:"sequencer"`
	OwnerPartner       EvidenceLaunch   `json:"owner_partner"`
}

// EvidenceVolume is one authority volume with its replica set R.
type EvidenceVolume struct {
	Volume   string   `json:"volume"`
	Epoch    string   `json:"epoch"`
	Replicas []string `json:"replicas"`
}

// EvidencePromise is the highest known transition promise.
type EvidencePromise struct {
	RegistryRevision string `json:"registry_revision"`
	Epoch            string `json:"epoch"`
	Term             string `json:"term"`
	Transition       string `json:"transition"`
}

// EvidenceIssued is one sequencer launch's issued frontier.
type EvidenceIssued struct {
	Sequencer     EvidenceLaunch `json:"sequencer"`
	IssuedThrough *string        `json:"issued_through"`
	Continuous    *bool          `json:"continuous"`
}

// EvidenceSelected is one volume's known cuts.
type EvidenceSelected struct {
	Volume      string       `json:"volume"`
	Serial      *string      `json:"serial"`
	Certificate *EvidenceRef `json:"certificate"`
	Visible     *string      `json:"visible"`
	Installed   *string      `json:"installed"`
	Checkpoint  *string      `json:"checkpoint"`
}

// EvidenceOrigin is one member launch of a predecessor S.
type EvidenceOrigin struct {
	Launch     EvidenceLaunch `json:"launch"`
	InReplicas bool           `json:"in_replicas"`
	Report     string         `json:"report"`
	Ref        *EvidenceRef   `json:"ref"`
	LostRAM    *bool          `json:"lost_ram"`
}

// EvidenceSource is one holder's durable prefix of one origin stream.
type EvidenceSource struct {
	Stream   EvidenceStream `json:"stream"`
	Holder   EvidenceLaunch `json:"holder"`
	Through  string         `json:"through"`
	Last     *EvidenceRef   `json:"last"`
	Verified bool           `json:"verified"`
}

// EvidenceExclusion is one predecessor launch's exclusion route.
type EvidenceExclusion struct {
	Launch              EvidenceLaunch `json:"launch"`
	Route               string         `json:"route"`
	Attestation         *string        `json:"attestation"`
	CacheDomainsCovered *bool          `json:"cache_domains_covered"`
}

// EvidenceSlot is one missing or uncertain slot.
type EvidenceSlot struct {
	Serial  string       `json:"serial"`
	Grant   *EvidenceRef `json:"grant"`
	Class   string       `json:"class"`
	Choice  *string      `json:"choice"`
	Result  string       `json:"result"`
	Request *string      `json:"request"`
}

// EvidenceContradiction preserves one pair of conflicting refs.
type EvidenceContradiction struct {
	First  EvidenceRef `json:"first"`
	Second EvidenceRef `json:"second"`
}

// EvidenceDependency is one missing dependency ref.
type EvidenceDependency struct {
	Kind string      `json:"kind"`
	Ref  EvidenceRef `json:"ref"`
}

// EvidencePin is one retained pin (RC05 categories).
type EvidencePin struct {
	Category string         `json:"category"`
	Stream   EvidenceStream `json:"stream"`
	ID       string         `json:"id"`
	From     *string        `json:"from"`
}

// EvidenceUsable is a verified checkpoint or complete source.
type EvidenceUsable struct {
	Kind   string         `json:"kind"`
	Holder EvidenceLaunch `json:"holder"`
	Ref    EvidenceRef    `json:"ref"`
}

// EvidenceChoice is one offered action. Exactly the fields its action names
// are set: Missing for WAIT, Launch for RECOVER_SOURCE, Artifact,
// Checkpoint and ExcludedSlots for RESTORE_BASELINE (SN10: the recovery-set
// digest, the set's closure checkpoint digest and the exact count of grant
// slots above the set's floors), AcceptLoss for ACCEPT_LOSS.
type EvidenceChoice struct {
	Action        string              `json:"action"`
	Missing       []string            `json:"missing"`
	Launch        *EvidenceLaunch     `json:"launch"`
	Artifact      *string             `json:"artifact"`
	Checkpoint    *string             `json:"checkpoint"`
	ExcludedSlots *string             `json:"excluded_slots"`
	AcceptLoss    *EvidenceAcceptLoss `json:"accept_loss"`
}

// EvidenceAcceptLoss is the content of an ACCEPT_LOSS offer.
type EvidenceAcceptLoss struct {
	Cuts            []EvidenceCut    `json:"cuts"`
	Suffixes        []EvidenceSuffix `json:"suffixes"`
	ExcludedSlots   string           `json:"excluded_slots"`
	UnknownOutcomes bool             `json:"unknown_outcomes"`
}

// EvidenceCut is one volume's loss cut.
type EvidenceCut struct {
	Volume string `json:"volume"`
	Serial string `json:"serial"`
}

// EvidenceSuffix is one excluded origin stream suffix (frames after After).
type EvidenceSuffix struct {
	Stream EvidenceStream `json:"stream"`
	After  string         `json:"after"`
}

// EncodeRecoveryEvidence normalizes (sorted arrays, [] for nil arrays),
// validates and returns the canonical bytes.
func EncodeRecoveryEvidence(v RecoveryEvidence) ([]byte, error) {
	normalizeEvidence(&v)
	if err := validateEvidence(v); err != nil {
		return nil, err
	}
	raw, err := json.Marshal(v)
	if err != nil {
		return nil, err
	}
	b, err := canonicalJSON(raw)
	if err != nil {
		return nil, err
	}
	if len(b) > MaxRecoveryEvidence {
		return nil, errors.New("admin: recovery evidence exceeds 4 MiB")
	}
	return b, nil
}

// DecodeRecoveryEvidence accepts only exact canonical bytes: unknown or
// aliased keys, duplicates, nulls for arrays, unsorted arrays, numbers for
// u64 values, escapes and trailing bytes are all rejected.
func DecodeRecoveryEvidence(data []byte) (RecoveryEvidence, error) {
	var v RecoveryEvidence
	if len(data) > MaxRecoveryEvidence {
		return v, errors.New("admin: recovery evidence exceeds 4 MiB")
	}
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&v); err != nil {
		return RecoveryEvidence{}, err
	}
	b, err := EncodeRecoveryEvidence(v)
	if err != nil {
		return RecoveryEvidence{}, err
	}
	if !bytes.Equal(b, data) {
		return RecoveryEvidence{}, errors.New("admin: noncanonical recovery evidence")
	}
	return v, nil
}

// RecoveryEvidenceDigest is the report digest: SHA-256 over the exact
// canonical bytes.
func RecoveryEvidenceDigest(canonical []byte) [32]byte { return sha256.Sum256(canonical) }

// canonicalJSON re-encodes through generic values: object keys sorted
// bytewise, numbers kept verbatim, no HTML escaping, no whitespace.
func canonicalJSON(raw []byte) ([]byte, error) {
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	var generic any
	if err := dec.Decode(&generic); err != nil {
		return nil, err
	}
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(generic); err != nil {
		return nil, err
	}
	return bytes.TrimSuffix(buf.Bytes(), []byte("\n")), nil
}

// normalizeEvidence sorts every keyed array and replaces nil arrays by
// empty ones. Choices keep their order: it is the offer order.
func normalizeEvidence(v *RecoveryEvidence) {
	v.Authorities = sortedBy(v.Authorities, func(a EvidenceAuthority) string { return a.Hash })
	for i := range v.Authorities {
		a := &v.Authorities[i]
		a.Admitted = sortedBy(a.Admitted, func(s string) string { return s })
		a.Volumes = sortedBy(a.Volumes, func(x EvidenceVolume) string { return x.Volume })
		for j := range a.Volumes {
			a.Volumes[j].Replicas = sortedBy(a.Volumes[j].Replicas, func(s string) string { return s })
		}
	}
	v.Issued = sortedBy(v.Issued, func(x EvidenceIssued) string { return launchKey(x.Sequencer) })
	v.Selected = sortedBy(v.Selected, func(x EvidenceSelected) string { return x.Volume })
	v.Origins = sortedBy(v.Origins, func(x EvidenceOrigin) string { return launchKey(x.Launch) })
	v.Sources = sortedBy(v.Sources, func(x EvidenceSource) string { return streamKey(x.Stream) + "|" + launchKey(x.Holder) })
	v.Exclusions = sortedBy(v.Exclusions, func(x EvidenceExclusion) string { return launchKey(x.Launch) })
	v.Slots = sortedBy(v.Slots, func(x EvidenceSlot) string { return u64Key(x.Serial) })
	v.Contradictions = sortedBy(v.Contradictions, func(x EvidenceContradiction) string { return refKey(x.First) + "|" + refKey(x.Second) })
	v.Dependencies = sortedBy(v.Dependencies, func(x EvidenceDependency) string { return x.Kind + "|" + refKey(x.Ref) })
	v.Pins = sortedBy(v.Pins, func(x EvidencePin) string { return x.Category + "|" + x.ID })
	v.Usable = sortedBy(v.Usable, func(x EvidenceUsable) string { return x.Kind + "|" + refKey(x.Ref) + "|" + launchKey(x.Holder) })
	if v.Choices == nil {
		v.Choices = []EvidenceChoice{}
	}
	for i := range v.Choices {
		c := &v.Choices[i]
		c.Missing = sortedBy(c.Missing, func(s string) string { return s })
		if c.AcceptLoss != nil {
			l := *c.AcceptLoss
			l.Cuts = sortedBy(l.Cuts, func(x EvidenceCut) string { return x.Volume })
			l.Suffixes = sortedBy(l.Suffixes, func(x EvidenceSuffix) string { return streamKey(x.Stream) })
			c.AcceptLoss = &l
		}
	}
}

// sortedBy returns a sorted copy (never nil) ordered by key.
func sortedBy[T any](in []T, key func(T) string) []T {
	out := slices.Clone(in)
	if out == nil {
		out = []T{}
	}
	slices.SortStableFunc(out, func(a, b T) int { return cmp.Compare(key(a), key(b)) })
	return out
}

// Sort keys. UUID and hex spellings have fixed width, so their string order
// is their byte order; u64 values are zero-padded to 20 digits.
func launchKey(l EvidenceLaunch) string { return l.Node + "/" + l.Incarnation }

func u64Key(s string) string {
	if len(s) >= 20 {
		return s
	}
	return strings.Repeat("0", 20-len(s)) + s
}

func streamKey(s EvidenceStream) string {
	return strings.Join([]string{s.Cluster, s.Volume, s.Generation, s.Configuration, u64Key(s.Epoch), s.Origin, s.Journal}, "/")
}

func refKey(r EvidenceRef) string {
	return fmt.Sprintf("%s/%s/%s/%05d/%s", streamKey(r.Stream), u64Key(r.Sequence), launchKey(r.Creator), r.Kind, r.SHA256)
}

// Scalar checks.

func checkUUID(s string) error {
	if len(s) != 36 || s == "00000000-0000-0000-0000-000000000000" {
		return fmt.Errorf("admin: evidence UUID %q", s)
	}
	for i, c := range s {
		hyphen := i == 8 || i == 13 || i == 18 || i == 23
		if hyphen != (c == '-') || (!hyphen && !isLowerHex(c)) {
			return fmt.Errorf("admin: evidence UUID %q", s)
		}
	}
	return nil
}

func checkHash(s string) error {
	if len(s) != 64 || strings.IndexFunc(s, func(c rune) bool { return !isLowerHex(c) }) >= 0 {
		return fmt.Errorf("admin: evidence hash %q", s)
	}
	return nil
}

func isLowerHex(c rune) bool { return c >= '0' && c <= '9' || c >= 'a' && c <= 'f' }

func checkU64(s string) error {
	n, err := strconv.ParseUint(s, 10, 64)
	if err != nil || strconv.FormatUint(n, 10) != s {
		return fmt.Errorf("admin: evidence u64 %q", s)
	}
	return nil
}

func checkOptU64(s *string) error {
	if s == nil {
		return nil
	}
	return checkU64(*s)
}

func checkEnum(what, s string, allowed []string) error {
	if !slices.Contains(allowed, s) {
		return fmt.Errorf("admin: evidence %s %q", what, s)
	}
	return nil
}

func checkTime(s string) error {
	t, err := time.Parse(time.RFC3339Nano, s)
	if err != nil || t.UTC().Format(time.RFC3339Nano) != s {
		return fmt.Errorf("admin: evidence time %q is not RFC 3339 UTC", s)
	}
	return nil
}

func checkLaunch(l EvidenceLaunch) error {
	return errors.Join(checkUUID(l.Node), checkUUID(l.Incarnation))
}

func checkStream(s EvidenceStream) error {
	return errors.Join(checkUUID(s.Cluster), checkUUID(s.Volume), checkUUID(s.Generation), checkUUID(s.Configuration),
		checkU64(s.Epoch), checkUUID(s.Origin), checkUUID(s.Journal))
}

func checkRef(r EvidenceRef) error {
	err := errors.Join(checkStream(r.Stream), checkU64(r.Sequence), checkLaunch(r.Creator), checkHash(r.SHA256))
	if r.Kind == 0 {
		err = errors.Join(err, errors.New("admin: evidence ref kind 0"))
	}
	return err
}

func checkOptRef(r *EvidenceRef) error {
	if r == nil {
		return nil
	}
	return checkRef(*r)
}

// unique rejects two entries with one sort key.
func unique[T any](what string, in []T, key func(T) string) error {
	for i := 1; i < len(in); i++ {
		if key(in[i-1]) == key(in[i]) {
			return fmt.Errorf("admin: duplicate evidence %s", what)
		}
	}
	return nil
}

// validateEvidence checks a normalized report against the schema.
func validateEvidence(v RecoveryEvidence) error {
	if v.Schema != EvidenceSchema {
		return fmt.Errorf("admin: evidence schema %q", v.Schema)
	}
	err := errors.Join(checkUUID(v.Cluster), checkUUID(v.Closure), checkLaunch(v.Observer), checkTime(v.ObservedAt),
		checkEnum("state", v.State, []string{EvidenceRecovering, EvidenceBlocked}),
		checkEnum("wait reason", v.WaitReason, evidenceWaitReasons))
	err = errors.Join(err, validateAuthorities(v.Authorities), validatePromise(v.Promise), validateCuts(v),
		validateOrigins(v), validateSlots(v), validateRefLists(v), validateChoices(v.Choices))
	return err
}

func validateAuthorities(as []EvidenceAuthority) error {
	err := unique("authority", as, func(a EvidenceAuthority) string { return a.Hash })
	for _, a := range as {
		err = errors.Join(err, checkHash(a.Hash), checkUUID(a.RecoveryGeneration), checkU64(a.RegistryRevision),
			checkLaunch(a.Sequencer), checkLaunch(a.OwnerPartner), unique("admitted node", a.Admitted, func(s string) string { return s }))
		for _, n := range a.Admitted {
			err = errors.Join(err, checkUUID(n))
		}
		err = errors.Join(err, unique("volume", a.Volumes, func(x EvidenceVolume) string { return x.Volume }))
		for _, vol := range a.Volumes {
			err = errors.Join(err, checkUUID(vol.Volume), checkU64(vol.Epoch), unique("replica", vol.Replicas, func(s string) string { return s }))
			for _, r := range vol.Replicas {
				err = errors.Join(err, checkUUID(r))
			}
		}
	}
	return err
}

func validatePromise(p *EvidencePromise) error {
	if p == nil {
		return nil
	}
	return errors.Join(checkU64(p.RegistryRevision), checkU64(p.Epoch), checkU64(p.Term), checkUUID(p.Transition))
}

func validateCuts(v RecoveryEvidence) error {
	err := unique("sequencer", v.Issued, func(x EvidenceIssued) string { return launchKey(x.Sequencer) })
	for _, i := range v.Issued {
		err = errors.Join(err, checkLaunch(i.Sequencer), checkOptU64(i.IssuedThrough))
	}
	err = errors.Join(err, unique("selected volume", v.Selected, func(x EvidenceSelected) string { return x.Volume }))
	for _, s := range v.Selected {
		err = errors.Join(err, checkUUID(s.Volume), checkOptU64(s.Serial), checkOptRef(s.Certificate),
			checkOptU64(s.Visible), checkOptU64(s.Installed), checkOptU64(s.Checkpoint))
	}
	err = errors.Join(err, unique("source", v.Sources, func(x EvidenceSource) string { return streamKey(x.Stream) + "|" + launchKey(x.Holder) }))
	for _, s := range v.Sources {
		err = errors.Join(err, checkStream(s.Stream), checkLaunch(s.Holder), checkU64(s.Through), checkOptRef(s.Last))
	}
	return err
}

// validateOrigins checks origins and exclusions. A MISSING or UNKNOWN
// report leaves the frontier unknown, so unknown_outcomes must be true.
func validateOrigins(v RecoveryEvidence) error {
	err := unique("origin", v.Origins, func(x EvidenceOrigin) string { return launchKey(x.Launch) })
	for _, o := range v.Origins {
		err = errors.Join(err, checkLaunch(o.Launch), checkEnum("report", o.Report, evidenceReports), checkOptRef(o.Ref))
		if (o.Report == "MISSING" || o.Report == "UNKNOWN") && !v.UnknownOutcomes {
			err = errors.Join(err, errors.New("admin: evidence hides unknown outcomes of a missing report"))
		}
	}
	err = errors.Join(err, unique("exclusion", v.Exclusions, func(x EvidenceExclusion) string { return launchKey(x.Launch) }))
	for _, x := range v.Exclusions {
		err = errors.Join(err, checkLaunch(x.Launch), checkEnum("route", x.Route, evidenceRoutes))
		if x.Attestation != nil {
			err = errors.Join(err, checkHash(*x.Attestation))
		}
	}
	return err
}

// validateSlots checks the slot list; any listed slot is an unknown outcome.
func validateSlots(v RecoveryEvidence) error {
	err := unique("slot", v.Slots, func(x EvidenceSlot) string { return u64Key(x.Serial) })
	for _, s := range v.Slots {
		err = errors.Join(err, checkU64(s.Serial), checkOptRef(s.Grant), checkEnum("class", s.Class, evidenceClasses),
			checkEnum("result", s.Result, evidenceResults))
		if s.Choice != nil {
			err = errors.Join(err, checkEnum("choice", *s.Choice, evidenceSlotChoices))
		}
		if s.Request != nil {
			err = errors.Join(err, checkUUID(*s.Request))
		}
	}
	if len(v.Slots) > 0 && !v.UnknownOutcomes {
		err = errors.Join(err, errors.New("admin: evidence lists slots but claims no unknown outcomes"))
	}
	return err
}

func validateRefLists(v RecoveryEvidence) error {
	var err error
	for _, c := range v.Contradictions {
		err = errors.Join(err, checkRef(c.First), checkRef(c.Second))
	}
	for _, d := range v.Dependencies {
		err = errors.Join(err, checkEnum("dependency", d.Kind, evidenceDependencies), checkRef(d.Ref))
	}
	err = errors.Join(err, unique("pin", v.Pins, func(x EvidencePin) string { return x.Category + "|" + x.ID }))
	for _, p := range v.Pins {
		err = errors.Join(err, checkEnum("pin category", p.Category, evidencePins), checkStream(p.Stream), checkOptU64(p.From))
		if p.ID == "" {
			err = errors.Join(err, errors.New("admin: evidence pin without id"))
		}
	}
	for _, u := range v.Usable {
		err = errors.Join(err, checkEnum("usable", u.Kind, evidenceUsable), checkLaunch(u.Holder), checkRef(u.Ref))
	}
	return err
}

// validateChoices requires exactly the field each action names.
func validateChoices(cs []EvidenceChoice) error {
	var err error
	for _, c := range cs {
		baseline := c.Artifact != nil
		if baseline != (c.Checkpoint != nil) || baseline != (c.ExcludedSlots != nil) {
			err = errors.Join(err, fmt.Errorf("admin: evidence action %s with a partial RESTORE_BASELINE body", c.Action))
		}
		if c.Checkpoint != nil {
			err = errors.Join(err, checkHash(*c.Checkpoint))
		}
		if c.ExcludedSlots != nil {
			err = errors.Join(err, checkU64(*c.ExcludedSlots))
		}
		shape := [4]bool{len(c.Missing) > 0, c.Launch != nil, baseline, c.AcceptLoss != nil}
		want := map[string]int{"WAIT": 0, "RECOVER_SOURCE": 1, "RESTORE_BASELINE": 2, "ACCEPT_LOSS": 3}
		k, ok := want[c.Action]
		if !ok {
			err = errors.Join(err, fmt.Errorf("admin: evidence action %q", c.Action))
			continue
		}
		for i, set := range shape {
			if set != (i == k) {
				err = errors.Join(err, fmt.Errorf("admin: evidence action %s with wrong fields", c.Action))
			}
		}
		if c.Launch != nil {
			err = errors.Join(err, checkLaunch(*c.Launch))
		}
		if c.Artifact != nil && *c.Artifact == "" {
			err = errors.Join(err, errors.New("admin: evidence empty artifact"))
		}
		err = errors.Join(err, validateAcceptLoss(c.AcceptLoss))
	}
	return err
}

func validateAcceptLoss(l *EvidenceAcceptLoss) error {
	if l == nil {
		return nil
	}
	err := checkU64(l.ExcludedSlots)
	if len(l.Cuts) == 0 {
		err = errors.Join(err, errors.New("admin: evidence accept-loss without a cut"))
	}
	err = errors.Join(err, unique("loss cut", l.Cuts, func(x EvidenceCut) string { return x.Volume }))
	for _, c := range l.Cuts {
		err = errors.Join(err, checkUUID(c.Volume), checkU64(c.Serial))
	}
	err = errors.Join(err, unique("loss suffix", l.Suffixes, func(x EvidenceSuffix) string { return streamKey(x.Stream) }))
	for _, s := range l.Suffixes {
		err = errors.Join(err, checkStream(s.Stream), checkU64(s.After))
	}
	return err
}
