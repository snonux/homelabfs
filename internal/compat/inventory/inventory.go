// Package inventory is the read-only on-disk version classifier of
// docs/spec/Versioning.md (EM09, rr3). It walks one store root through an
// io/fs.FS, which has no write, rename, truncate or delete method, so the walk
// can only open files for reading. Each version marker it finds is reported
// as exactly one Versioning "Refusal outcomes" class: SUPPORTED,
// UNSUPPORTED_VERSION, FOREIGN or CORRUPT. A refusal never rewrites, formats,
// skips, truncates, renames or deletes state. The opt-in replication-serve version
// gate uses this before opening a normal unit.
package inventory

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"path"
	"slices"
	"strings"

	"git.buetow.org/homelabfs/internal/compat"
	"git.buetow.org/homelabfs/internal/fsapi"
)

// Capabilities is the set of format families one reader binary decodes.
type Capabilities uint8

const (
	// V1 reads journal 1.0, v1 segments and the JSON v1 store markers.
	V1 Capabilities = 1 << iota
	// Normal3 reads HFSNREC 3.x frames, origin-v3 paths and normal3 markers.
	Normal3
	// E2 reads emergency 2.0/2.1 markers at the levels the decided rules of
	// Versioning "EM09 implementation decisions" name.
	E2
	// Store3 reads store marker 3.0 (task g55, Storage-core design 4.1):
	// the v1 local core with block checksums in data/index.db. Catalog
	// images stay 1.0 until S6.
	Store3
)

// Has reports whether every capability in want is present.
func (c Capabilities) Has(want Capabilities) bool { return c&want == want }

// Reader describes the classifying reader: its capabilities and the identity
// it was configured for. A zero UUID is not compared.
type Reader struct {
	// MatchNormalStream requires every decoded normal frame to belong
	// to its complete stream path in the daemon's normal-journal tree.
	MatchNormalStream bool
	// TakesCutEnd accepts what a power cut or a stop of the guest leaves, and this build starts on: a file that ends before its
	// version, a normal frame file that ends within its frame, if what is there has the mark and the major of a normal frame
	// (Takeover part 13), a record of a start that is not whole, and what a start set aside, also empty or damaged. Unset, these are
	// CORRUPT, but for a torn end that begins as a frame and a whole divergent one.
	TakesCutEnd bool
	Caps        Capabilities
	Cluster     fsapi.UUID
	Node        fsapi.UUID
	Volume      fsapi.UUID
}

// Surface numbers follow the Versioning surface table.
const (
	SurfaceV1Segment      = "S2"
	SurfaceNormal3Origin  = "S6"
	SurfaceNormal3Private = "S7"
	// SurfaceNormal3Evidence is torn evidence below origin-v3/torn-evidence:
	// part of S6, preserved bytes checked by magic and major only.
	SurfaceNormal3Evidence = "S6-torn"
	SurfaceE2Segment       = "S8"
	SurfaceStoreMarker     = "S14"
	SurfaceCatalog         = "S16"
	SurfaceStorageManif    = "S17"
	SurfaceStorageCurrent  = "S18"
	SurfaceCheckpointRoot  = "S19"
	SurfaceE2Checkpoint    = "S20"
	SurfaceControlBinding  = "S27"
	SurfaceUnexpected      = "-"
)

// Finding classifies one file. Family 0 means the bytes named no known
// family. Major and Minor are the found version.
type Finding struct {
	Path    string
	Surface string
	Family  compat.Family
	Major   uint16
	Minor   uint16
	Outcome compat.Outcome
	Detail  string
}

func (f Finding) String() string {
	return fmt.Sprintf("%s %s family=%d version=%d.%d %s: %s", f.Path, f.Surface, f.Family, f.Major, f.Minor, OutcomeName(f.Outcome), f.Detail)
}

// OutcomeName returns the Versioning spelling of o.
func OutcomeName(o compat.Outcome) string {
	switch o {
	case compat.OutcomeSupported:
		return "SUPPORTED"
	case compat.OutcomeUnsupportedVersion:
		return "UNSUPPORTED_VERSION"
	case compat.OutcomeForeign:
		return "FOREIGN"
	case compat.OutcomeCorrupt:
		return "CORRUPT"
	}
	return "UNKNOWN"
}

// Report lists findings sorted by path.
type Report struct {
	Findings []Finding
}

// Supported reports whether every finding is SUPPORTED. A root with no
// marker at all is not supported: there is nothing to open.
func (r Report) Supported() bool {
	if len(r.Findings) == 0 {
		return false
	}
	for _, f := range r.Findings {
		if f.Outcome != compat.OutcomeSupported {
			return false
		}
	}
	return true
}

// Refusals returns the findings that are not SUPPORTED.
func (r Report) Refusals() []Finding {
	var out []Finding
	for _, f := range r.Findings {
		if f.Outcome != compat.OutcomeSupported {
			out = append(out, f)
		}
	}
	return out
}

// MaxEntries bounds one walk so a hostile tree cannot grow a report without
// limit.
const MaxEntries = 1 << 20

// ErrTooManyEntries is returned when a root holds more than MaxEntries.
var ErrTooManyEntries = errors.New("inventory: entry limit exceeded")

// Walk classifies every version marker below root. It follows no symlink:
// a non-regular, non-directory entry is reported as CORRUPT and not opened.
// Files that are not version markers (payloads, staging, unknown names
// outside the journal paths) are not reported. The error is non-nil only
// when the tree cannot be listed or read; classification never fails.
func Walk(root fs.FS, r Reader) (Report, error) {
	var rep Report
	entries := 0
	err := fs.WalkDir(root, ".", func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if entries++; entries > MaxEntries {
			return ErrTooManyEntries
		}
		if d.IsDir() {
			return nil
		}
		f, ok, err := classifyEntry(root, p, d, r)
		if err != nil {
			return err
		}
		if ok {
			rep.Findings = append(rep.Findings, f)
		}
		return nil
	})
	if err != nil {
		return Report{}, err
	}
	checkStorePair(&rep)
	slices.SortFunc(rep.Findings, func(a, b Finding) int { return strings.Compare(a.Path, b.Path) })
	return rep, nil
}

func classifyEntry(root fs.FS, p string, d fs.DirEntry, r Reader) (Finding, bool, error) {
	if !d.Type().IsRegular() {
		return Finding{Path: p, Surface: SurfaceUnexpected, Outcome: compat.OutcomeCorrupt, Detail: "non-regular entry " + d.Type().String()}, true, nil
	}
	return classifyFile(root, p, r)
}

// ClassifyOne classifies one file as Walk does. One that Walk does not report is CORRUPT here: the caller says that it is a marker.
func ClassifyOne(root fs.FS, p string, d fs.DirEntry, r Reader) (Finding, error) {
	f, ok, err := classifyEntry(root, p, d, r)
	if err == nil && !ok {
		f = Finding{Path: p, Surface: SurfaceUnexpected, Outcome: compat.OutcomeCorrupt, Detail: "not a name that this place has"}
	}
	return f, err
}

// classifyFile dispatches on the path. ok is false for a non-marker file.
func classifyFile(root fs.FS, p string, r Reader) (Finding, bool, error) {
	parts := strings.Split(p, "/")
	base := parts[len(parts)-1]
	if i := slices.IndexFunc(parts, func(s string) bool { return s == "origin-v3" || s == "replica-v3" }); i >= 0 {
		f, err := classifyOriginFile(root, p, parts[i+1:], r)
		return f, true, err
	}
	if i := slices.Index(parts, "segments"); i >= 0 && i < len(parts)-1 {
		f, err := classifySegmentFile(root, p, parts[i+1:], r)
		return f, true, err
	}
	parent := ""
	if len(parts) > 1 {
		parent = parts[len(parts)-2]
	}
	kind, ok := markerKind(base, parent, parts)
	if !ok {
		return Finding{}, false, nil
	}
	raw, tooLong, err := readBounded(root, p, kind.limit)
	if err != nil {
		return Finding{}, false, err
	}
	f := Finding{Path: p, Surface: kind.surface}
	if tooLong {
		f.Outcome, f.Detail = compat.OutcomeCorrupt, fmt.Sprintf("larger than %d bytes", kind.limit)
		return f, true, nil
	}
	kind.classify(&f, raw, parent, r)
	return f, true, nil
}

type markerSpec struct {
	surface  string
	limit    int64
	classify func(f *Finding, raw []byte, parent string, r Reader)
}

// markerKind recognizes the named marker files of the surface table.
func markerKind(base, parent string, parts []string) (markerSpec, bool) {
	inCheckpoints := len(parts) >= 3 && parts[len(parts)-3] == "checkpoints"
	switch {
	case base == "format.json" && (parent == "data" || parent == "journal"):
		return markerSpec{SurfaceStoreMarker, 4096, classifyStoreMarker}, true
	case base == "catalog.json" && inCheckpoints:
		return markerSpec{SurfaceCatalog, 16 << 20, classifyCatalog}, true
	case base == "manifest.json" && inCheckpoints:
		return markerSpec{SurfaceStorageManif, 16 << 20, classifyStorageManifest}, true
	case base == "manifest.hfs":
		return markerSpec{SurfaceE2Checkpoint, 4 << 20, classifyE2Manifest}, true
	case strings.HasPrefix(base, "manifest-") && strings.HasSuffix(base, ".json"):
		return markerSpec{SurfaceCheckpointRoot, 2 << 20, classifyRootManifest}, true
	case base == "CURRENT":
		return markerSpec{SurfaceStorageCurrent, 4096, classifyCurrent}, true
	case base == "cluster.json":
		return markerSpec{SurfaceControlBinding, 4096, classifyClusterBinding}, true
	case parent == "incarnations" && strings.HasSuffix(base, ".json"):
		return markerSpec{SurfaceControlBinding, 4096, classifyIncarnation}, true
	}
	return markerSpec{}, false
}

// readBounded reads at most limit bytes; tooLong reports a larger file.
func readBounded(root fs.FS, p string, limit int64) (raw []byte, tooLong bool, err error) {
	f, err := root.Open(p)
	if err != nil {
		return nil, false, err
	}
	defer func() {
		if cerr := f.Close(); cerr != nil && err == nil {
			err = cerr
		}
	}()
	raw, err = io.ReadAll(io.LimitReader(f, limit+1))
	if err != nil {
		return nil, false, err
	}
	if int64(len(raw)) > limit {
		return nil, true, nil
	}
	return raw, false, nil
}

// checkStorePair applies Backing-store: the data and journal markers of one
// store must agree on identity and version. A disagreeing journal marker is
// CORRUPT; the data marker keeps its own classification.
func checkStorePair(rep *Report) {
	byDir := map[string]int{}
	for i, f := range rep.Findings {
		if f.Surface == SurfaceStoreMarker && f.Outcome == compat.OutcomeSupported && path.Base(path.Dir(f.Path)) == "data" {
			byDir[path.Dir(path.Dir(f.Path))] = i
		}
	}
	for i, f := range rep.Findings {
		if f.Surface != SurfaceStoreMarker || f.Outcome != compat.OutcomeSupported || path.Base(path.Dir(f.Path)) != "journal" {
			continue
		}
		j, ok := byDir[path.Dir(path.Dir(f.Path))]
		if !ok {
			continue
		}
		d := rep.Findings[j]
		if d.Major != f.Major || d.Minor != f.Minor || d.Detail != f.Detail {
			rep.Findings[i].Outcome = compat.OutcomeCorrupt
			rep.Findings[i].Detail = "data and journal markers disagree: " + d.Detail + " vs " + f.Detail
		}
	}
}
