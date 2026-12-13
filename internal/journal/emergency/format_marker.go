package emergency

import (
	"bytes"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
)

// ErrMarker reports a data/journal format.json marker that is not the exact
// canonical major-2 form.
var ErrMarker = errors.New("emergency: invalid format marker")

// Marker roles and magic (Backing-store l.173-175).
const (
	MarkerMagic   = "HOMELABFS-STORE"
	MarkerData    = "data"
	MarkerJournal = "journal"
)

// FormatMarker is a data or journal `format.json` of a migrated unit
// (l.866-873): the exact v1 ordered field schema `magic, major, minor,
// role, volume_uuid, root_object_id{home_uuid, allocation_uuid}` with
// major 2. Minor is the unit's emergency minor (0 for 2.0, 1 for 2.1;
// EM06 decision 11). A v1 store reader rejects major 2 before reading
// payloads.
type FormatMarker struct {
	Minor  uint16
	Role   string
	Volume UUID
	Root   ObjectID
}

type markerRoot struct {
	Home       string `json:"home_uuid"`
	Allocation string `json:"allocation_uuid"`
}

type markerWire struct {
	Magic  string     `json:"magic"`
	Major  uint16     `json:"major"`
	Minor  uint16     `json:"minor"`
	Role   string     `json:"role"`
	Volume string     `json:"volume_uuid"`
	Root   markerRoot `json:"root_object_id"`
}

// Validate enforces a known minor and role and nonzero identities.
func (m FormatMarker) Validate() error {
	if err := checkMinor(m.Minor); err != nil {
		return err
	}
	if m.Role != MarkerData && m.Role != MarkerJournal {
		return fmt.Errorf("%w: role %q", ErrMarker, m.Role)
	}
	return requireUUIDs(namedUUID{"marker volume", m.Volume}, namedUUID{"root home", m.Root.Home},
		namedUUID{"root allocation", m.Root.Allocation})
}

// EncodeFormatMarker returns compact UTF-8 JSON in schema order with no
// insignificant whitespace, canonical lowercase UUIDs and exactly one
// final LF.
func EncodeFormatMarker(m FormatMarker) ([]byte, error) {
	if err := m.Validate(); err != nil {
		return nil, err
	}
	raw, err := json.Marshal(markerWire{Magic: MarkerMagic, Major: ObjectMajor, Minor: m.Minor, Role: m.Role,
		Volume: uuidString(m.Volume), Root: markerRoot{Home: uuidString(m.Root.Home), Allocation: uuidString(m.Root.Allocation)}})
	if err != nil {
		return nil, err
	}
	return append(raw, '\n'), nil
}

// DecodeFormatMarker accepts only the exact canonical bytes: it decodes,
// re-encodes and compares, so reordered or duplicate fields, whitespace,
// unknown fields, a missing LF, noncanonical UUIDs, major 1 and unknown
// minors are all rejected without interpreting any payload.
func DecodeFormatMarker(b []byte) (FormatMarker, error) {
	dec := json.NewDecoder(bytes.NewReader(b))
	dec.DisallowUnknownFields()
	var w markerWire
	if err := dec.Decode(&w); err != nil {
		return FormatMarker{}, fmt.Errorf("%w: %v", ErrMarker, err)
	}
	if w.Magic != MarkerMagic {
		return FormatMarker{}, fmt.Errorf("%w: magic %q", ErrMarker, w.Magic)
	}
	if w.Major != ObjectMajor {
		return FormatMarker{}, fmt.Errorf("%w: store major %d", ErrVersion, w.Major)
	}
	m := FormatMarker{Minor: w.Minor, Role: w.Role}
	var err error
	if m.Volume, err = parseUUID(w.Volume); err != nil {
		return FormatMarker{}, err
	}
	if m.Root.Home, err = parseUUID(w.Root.Home); err != nil {
		return FormatMarker{}, err
	}
	if m.Root.Allocation, err = parseUUID(w.Root.Allocation); err != nil {
		return FormatMarker{}, err
	}
	canonical, err := EncodeFormatMarker(m)
	if err != nil {
		return FormatMarker{}, err
	}
	if !bytes.Equal(canonical, b) {
		return FormatMarker{}, fmt.Errorf("%w: not the canonical encoding", ErrMarker)
	}
	return m, nil
}

// CheckMarkerPair requires a data and a journal marker that agree on
// version and identity (Backing-store l.176).
func CheckMarkerPair(data, journal FormatMarker) error {
	if data.Role != MarkerData || journal.Role != MarkerJournal {
		return fmt.Errorf("%w: roles %q and %q", ErrMarker, data.Role, journal.Role)
	}
	if data.Minor != journal.Minor || data.Volume != journal.Volume || data.Root != journal.Root {
		return fmt.Errorf("%w: data and journal markers disagree", ErrMarker)
	}
	return nil
}

func uuidString(u UUID) string {
	h := hex.EncodeToString(u[:])
	return h[0:8] + "-" + h[8:12] + "-" + h[12:16] + "-" + h[16:20] + "-" + h[20:]
}

// parseUUID accepts only the canonical lowercase hyphenated spelling.
func parseUUID(s string) (UUID, error) {
	var u UUID
	if len(s) != 36 || s[8] != '-' || s[13] != '-' || s[18] != '-' || s[23] != '-' {
		return u, fmt.Errorf("%w: uuid %q", ErrMarker, s)
	}
	h := s[0:8] + s[9:13] + s[14:18] + s[19:23] + s[24:]
	b, err := hex.DecodeString(h)
	if err != nil || hex.EncodeToString(b) != h {
		return u, fmt.Errorf("%w: uuid %q", ErrMarker, s)
	}
	copy(u[:], b)
	return u, nil
}
