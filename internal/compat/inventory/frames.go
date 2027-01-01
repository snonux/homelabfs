package inventory

import (
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"hash/crc32"
	"io"
	"io/fs"
	"path"
	"strings"

	"git.buetow.org/homelabfs/internal/compat"
	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/emergency"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/journal/segment"
)

const (
	v1Magic      = "HFSJREC\x00"
	normalMagic  = "HFSNREC\x00"
	normalObject = "HFSNOBJ\x00"
	e2Header     = record.HeaderSize
	prefixBytes  = 24
)

// privateMagics are the normal3 private markers below origin-v3 (S7:
// Checkpoints l.311-315, l.522-528; seal, exclusion, origin anchor
// a<index>.anchor and promise files).
var privateMagics = map[string]bool{
	"HFSNSEAL": true, "HFSNEXA\x00": true, "HFSNANCH": true, "HFSNRCLM": true, "HFSNSTGI": true,
	"HFSNSTGD": true, "HFSNROOT": true, "HFSNPRM\x00": true, "HFSNPRC\x00": true,
}

// FrameResult classifies one complete journal frame. V1 is set only when the
// frame was decoded, and then only by the v1 decoder record.Decode.
type FrameResult struct {
	Stream  record.OriginStream // decoded normal frame only
	Family  compat.Family
	Major   uint16
	Minor   uint16
	Kind    uint16
	Outcome compat.Outcome
	Detail  string
	V1      *record.Record
}

// frameFamily names the family the magic and major select, or 0.
func frameFamily(b []byte) compat.Family {
	if len(b) < 10 {
		return 0
	}
	switch string(b[:8]) {
	case v1Magic:
		switch binary.BigEndian.Uint16(b[8:]) {
		case 1:
			return compat.FamilyLegacy
		case 2:
			return compat.FamilyEmergency
		}
	case normalMagic:
		return compat.FamilyNormal
	}
	return 0
}

// ClassifyFrame dispatches one complete frame by magic and major to the
// strict decoder of exactly that family, and only when caps include it:
// HFSJREC 1.0 to record.Decode, HFSNREC 3.x to record.DecodeNormal, HFSJREC
// 2.x to the E2 envelope check. No decoder ever sees another family's bytes,
// so an E2 reader decodes v1 only through the v1 decoder.
func ClassifyFrame(caps Capabilities, b []byte) FrameResult {
	var res FrameResult
	if len(b) < prefixBytes {
		res.Outcome, res.Detail = compat.OutcomeCorrupt, "torn frame prefix"
		return res
	}
	res.Major, res.Minor, res.Kind = binary.BigEndian.Uint16(b[8:]), binary.BigEndian.Uint16(b[10:]), binary.BigEndian.Uint16(b[12:])
	if string(b[:8]) == v1Magic {
		res.Kind = binary.BigEndian.Uint16(b[14:])
	}
	res.Family = frameFamily(b)
	need := map[compat.Family]Capabilities{compat.FamilyLegacy: V1, compat.FamilyNormal: Normal3, compat.FamilyEmergency: E2}[res.Family]
	switch {
	case res.Family == 0 && string(b[:8]) == v1Magic:
		res.Outcome, res.Detail = compat.OutcomeUnsupportedVersion, fmt.Sprintf("HFSJREC major %d is not defined", res.Major)
	case res.Family == 0:
		res.Outcome, res.Detail = compat.OutcomeCorrupt, fmt.Sprintf("unknown frame magic %q", b[:8])
	case !caps.Has(need):
		res.Outcome, res.Detail = compat.OutcomeUnsupportedVersion, fmt.Sprintf("family %d frame %d.%d needs a reader this binary lacks", res.Family, res.Major, res.Minor)
	case res.Family == compat.FamilyLegacy:
		rec, err := record.Decode(b)
		res.Outcome, res.Detail = recordOutcome(err, "v1 frame")
		if err == nil {
			res.V1 = &rec
		}
	case res.Family == compat.FamilyNormal:
		rec, err := record.DecodeNormal(b)
		if err == nil {
			res.Stream = rec.Stream
		}
		res.Outcome, res.Detail = recordOutcome(err, "normal3 frame")
	default:
		res.Outcome, res.Detail = e2FrameEnvelope(b)
	}
	return res
}

// recordOutcome maps a record codec error: Unsupported is a version refusal,
// Torn and Corrupt (and anything else) are CORRUPT.
func recordOutcome(err error, what string) (compat.Outcome, string) {
	if err == nil {
		return compat.OutcomeSupported, what + " decoded"
	}
	var re *record.Error
	if errors.As(err, &re) && re.Kind == record.Unsupported {
		return compat.OutcomeUnsupportedVersion, err.Error()
	}
	return compat.OutcomeCorrupt, err.Error()
}

// e2FrameEnvelope checks a journal 2.0/2.1 frame at the envelope level the
// v1 framing rules fix (Emergency-format l.123-124): magic, major 2, minor 0
// or 1, header length 144, zero flags, lengths and CRC32C. The full E2 frame
// decoder belongs to EM05 (Versioning "EM09 implementation decisions").
func e2FrameEnvelope(b []byte) (compat.Outcome, string) {
	minor := binary.BigEndian.Uint16(b[10:])
	if minor > 1 {
		return compat.OutcomeUnsupportedVersion, fmt.Sprintf("E2 frame 2.%d is not defined", minor)
	}
	if len(b) < e2Header+4 {
		return compat.OutcomeCorrupt, "torn E2 header"
	}
	if binary.BigEndian.Uint16(b[12:]) != e2Header || binary.BigEndian.Uint32(b[16:]) != 0 {
		return compat.OutcomeCorrupt, "E2 header length or flags"
	}
	total, size := uint64(binary.BigEndian.Uint32(b[20:])), uint64(binary.BigEndian.Uint32(b[24:]))
	if total != uint64(len(b)) || total != e2Header+4+size || total > record.MaxFrame {
		return compat.OutcomeCorrupt, "E2 frame lengths"
	}
	if crc32.Checksum(b[:len(b)-4], crc32.MakeTable(crc32.Castagnoli)) != binary.BigEndian.Uint32(b[len(b)-4:]) {
		return compat.OutcomeCorrupt, "E2 frame CRC32C"
	}
	return compat.OutcomeSupported, fmt.Sprintf("E2 2.%d envelope accepted; full decode is EM05's", minor)
}

// ClassifyObject classifies one standalone object: HFS2OBJ 2.0 through
// emergency.DecodeObject, HFS2OBJ 2.1 at the same envelope level, and
// HFSNOBJ 3.0 through the normal3 object decoders. Kind is the object kind.
func ClassifyObject(caps Capabilities, b []byte) FrameResult {
	var res FrameResult
	if len(b) < prefixBytes {
		res.Outcome, res.Detail = compat.OutcomeCorrupt, "torn object prefix"
		return res
	}
	res.Major, res.Minor, res.Kind = binary.BigEndian.Uint16(b[8:]), binary.BigEndian.Uint16(b[10:]), binary.BigEndian.Uint16(b[12:])
	switch string(b[:8]) {
	case emergency.ObjectMagic:
		res.Family = compat.FamilyEmergency
		res.Outcome, res.Detail = e2Object(caps, b, res.Major, res.Minor)
	case normalObject:
		res.Family = compat.FamilyNormal
		res.Outcome, res.Detail = normalObjectOutcome(caps, b, res.Kind)
	default:
		res.Outcome, res.Detail = compat.OutcomeCorrupt, fmt.Sprintf("unknown object magic %q", b[:8])
	}
	return res
}

func e2Object(caps Capabilities, b []byte, major, minor uint16) (compat.Outcome, string) {
	switch {
	case !caps.Has(E2):
		return compat.OutcomeUnsupportedVersion, "HFS2OBJ needs an E2 reader"
	case major != emergency.ObjectMajor || minor > 1:
		return compat.OutcomeUnsupportedVersion, fmt.Sprintf("HFS2OBJ %d.%d is not defined", major, minor)
	case minor == 0:
		if _, err := emergency.DecodeObject(b); err != nil {
			return compat.OutcomeCorrupt, err.Error()
		}
		return compat.OutcomeSupported, "HFS2OBJ 2.0 envelope decoded"
	}
	// 2.1 shares the 2.0 envelope layout (Emergency-format D1).
	kind := emergency.Kind(binary.BigEndian.Uint16(b[12:]))
	switch {
	case len(b) > emergency.ObjectMaxLength || !kind.Known() || binary.BigEndian.Uint16(b[14:]) != 0:
		return compat.OutcomeCorrupt, "HFS2OBJ 2.1 envelope"
	case uint64(binary.BigEndian.Uint32(b[16:])) != uint64(len(b)-emergency.ObjectOverhead):
		return compat.OutcomeCorrupt, "HFS2OBJ 2.1 payload length"
	case crc32.Checksum(b[:len(b)-4], crc32.MakeTable(crc32.Castagnoli)) != binary.BigEndian.Uint32(b[len(b)-4:]):
		return compat.OutcomeCorrupt, "HFS2OBJ 2.1 CRC32C"
	}
	return compat.OutcomeSupported, "HFS2OBJ 2.1 envelope accepted"
}

func normalObjectOutcome(caps Capabilities, b []byte, kind uint16) (compat.Outcome, string) {
	if !caps.Has(Normal3) {
		return compat.OutcomeUnsupportedVersion, "HFSNOBJ needs a normal3 reader"
	}
	var err error
	switch kind {
	case 1:
		_, err = record.DecodeNormalAuthority(b)
	case 2:
		_, err = record.DecodeClosureCheckpoint(b)
	default:
		err = &record.Error{Kind: record.Unsupported, Detail: fmt.Sprintf("normal object kind %d", kind)}
	}
	return recordOutcome(err, "normal3 object")
}

// classifySegmentFile classifies one file below segments/ (S2) or
// segments/v2/ (S8): every frame must be of the path's family.
func classifySegmentFile(root fs.FS, p string, rel []string, r Reader) (Finding, error) {
	f := Finding{Path: p, Surface: SurfaceV1Segment}
	want := compat.FamilyLegacy
	if rel[0] == "v2" {
		f.Surface, want, rel = SurfaceE2Segment, compat.FamilyEmergency, rel[1:]
	}
	if err := classifyFrameFile(root, &f, want, r); err != nil {
		return f, err
	}
	if len(rel) > 1 {
		pathIdentity(&f, rel[0], r.Volume, "volume")
	}
	return f, nil
}

// classifyOriginFile classifies one file below origin-v3/ (S6, S7). Its
// first eight bytes select a frame file or a private marker.
func classifyOriginFile(root fs.FS, p string, rel []string, r Reader) (Finding, error) {
	f := Finding{Path: p, Surface: SurfaceNormal3Origin}
	head, err := readHead(root, p, 10)
	if err != nil {
		return f, err
	}
	aside := len(rel) > 0 && (rel[0] == "torn-evidence" || rel[0] == "divergent-evidence")
	switch {
	// Empty, cut or damaged, which is why it is there. Of divergent-evidence only the names are used. A torn end is read again for a
	// takeover report (receiver.BegunAside), so what begins as a frame goes on to the rule below, which looks at its major.
	case r.TakesCutEnd && aside && r.Caps.Has(Normal3) && (rel[0] == "divergent-evidence" || strings.HasSuffix(p, ".json") || len(head) < 8 && cutMark(head) || bytes.HasPrefix(head, []byte("HFSNSEAL"))):
		f.Surface, f.Family, f.Outcome, f.Detail = SurfaceNormal3Evidence, compat.FamilyNormal, compat.OutcomeSupported, "set aside"
	// Torn tails kept as evidence: everything under torn-evidence/ (segment
	// recovery), and the .partial torn final frame the divergent-suffix
	// quarantine moves unchanged under divergent-evidence/
	// (segment.SuffixTornEvidencePath). Complete divergent frames fall
	// through to the frame rule below.
	case len(rel) > 0 && rel[0] == "torn-evidence",
		len(rel) > 0 && rel[0] == "divergent-evidence" && strings.HasSuffix(p, ".partial"):
		classifyTornEvidence(&f, head, r.Caps)
	case len(head) >= 8 && string(head[:8]) == normalMagic:
		if err := classifyFrameFile(root, &f, compat.FamilyNormal, r); err != nil {
			return f, err
		}
	case len(head) >= 8 && privateMagics[string(head[:8])]:
		classifyPrivate(&f, head[:8], r.Caps)
		return f, nil
	case r.TakesCutEnd && len(head) < 8 && cutMark(head):
		cutEnd(&f)
	default:
		corrupt(&f, "unknown file under origin-v3")
		return f, nil
	}
	// origin-v3/<cluster>/<volume>/...; evidence trees insert one component.
	if aside {
		rel = rel[1:]
	}
	if len(rel) > 2 {
		pathIdentity(&f, rel[0], r.Cluster, "cluster")
		pathIdentity(&f, rel[1], r.Volume, "volume")
	}
	return f, nil
}

func classifyPrivate(f *Finding, magic []byte, caps Capabilities) {
	f.Surface, f.Family = SurfaceNormal3Private, compat.FamilyNormal
	name := bytes.TrimRight(magic, "\x00")
	if !caps.Has(Normal3) {
		unsupported(f, fmt.Sprintf("normal3 private marker %q needs a normal3 reader", name))
		return
	}
	f.Outcome, f.Detail = compat.OutcomeSupported, fmt.Sprintf("normal3 private marker %q; its owner validates the version", name)
}

// classifyTornEvidence classifies a file below origin-v3/torn-evidence: the
// s<seq>.<sha>.partial that segment recovery renames out of a stream and
// keeps (segment.TornEvidencePath). It is torn by definition, so only its
// leading bytes are checked: a prefix of the HFSNREC magic and, when present,
// major 3. The torn tail itself is allowed and never decoded.
func classifyTornEvidence(f *Finding, head []byte, caps Capabilities) {
	f.Surface = SurfaceNormal3Evidence
	n := min(len(head), len(normalMagic))
	if n == 0 || string(head[:n]) != normalMagic[:n] {
		corrupt(f, "torn evidence without an HFSNREC prefix")
		return
	}
	f.Family = compat.FamilyNormal
	if !caps.Has(Normal3) {
		unsupported(f, "normal3 torn evidence needs a normal3 reader")
		return
	}
	if len(head) >= 10 {
		if f.Major = binary.BigEndian.Uint16(head[8:]); f.Major != record.NormalMajor {
			unsupported(f, fmt.Sprintf("torn evidence of HFSNREC major %d", f.Major))
			return
		}
	}
	f.Outcome, f.Detail = compat.OutcomeSupported, "preserved torn evidence; magic and major checked, torn tail allowed"
}

// readHead reads at most n leading bytes of one file.
func readHead(root fs.FS, p string, n int64) (head []byte, err error) {
	f, err := root.Open(p)
	if err != nil {
		return nil, err
	}
	defer func() {
		if cerr := f.Close(); cerr != nil && err == nil {
			err = cerr
		}
	}()
	return io.ReadAll(io.LimitReader(f, n))
}

// pathIdentity turns a SUPPORTED finding FOREIGN when a path component names
// another identity than the configured one. An unparsable component is
// CORRUPT.
func pathIdentity(f *Finding, component string, want fsapi.UUID, what string) {
	if f.Outcome != compat.OutcomeSupported {
		return
	}
	u, err := fsapi.ParseUUID(component)
	switch {
	case err != nil || !u.Valid():
		corrupt(f, what+" path component "+component)
	case want.Valid() && u != want:
		f.Outcome, f.Detail = compat.OutcomeForeign, what+" "+u.String()+" in path, configured "+want.String()
	}
}

// classifyFrameFile reads the frames of one segment file in order. The first
// refused frame decides the finding; nothing after it is read (Journal-format
// l.143-148: never scan past). A torn final frame is CORRUPT here: the
// inventory is a version gate, and segment recovery owns torn tails.
func classifyFrameFile(root fs.FS, f *Finding, want compat.Family, reader Reader) (err error) {
	file, err := root.Open(f.Path)
	if err != nil {
		return err
	}
	defer func() {
		if cerr := file.Close(); cerr != nil && err == nil {
			err = cerr
		}
	}()
	in := io.LimitReader(file, record.MaxSegment+1)
	read, frames := int64(0), 0
	for {
		frame, rerr := nextFrame(in)
		if rerr == io.EOF && frames == 0 {
			if reader.TakesCutEnd && want == compat.FamilyNormal {
				cutEnd(f)
				return nil
			}
			corrupt(f, "empty segment file")
			return nil
		}
		if rerr == io.EOF {
			f.Outcome = compat.OutcomeSupported
			f.Detail = fmt.Sprintf("%d frames accepted", frames)
			return nil
		}
		if rerr != nil {
			if !isFormatError(rerr) {
				return rerr
			}
			var fe *formatError
			if errors.As(rerr, &fe) && fe.cut && frames == 0 && reader.TakesCutEnd && want == compat.FamilyNormal && cutNormal(fe.head) {
				cutEnd(f)
				return nil
			}
			corrupt(f, fmt.Sprintf("frame %d: %v", frames, rerr))
			return nil
		}
		if read += int64(len(frame)); read > record.MaxSegment {
			corrupt(f, "segment larger than the format limit")
			return nil
		}
		if !acceptFrame(f, frame, frames, want, reader) {
			return nil
		}
		frames++
	}
}

// acceptFrame classifies one frame into f and reports whether to continue.
func acceptFrame(f *Finding, frame []byte, index int, want compat.Family, reader Reader) bool {
	fam := frameFamily(frame)
	if fam != 0 && fam != want {
		f.Family, f.Major, f.Minor = fam, binary.BigEndian.Uint16(frame[8:]), binary.BigEndian.Uint16(frame[10:])
		corrupt(f, fmt.Sprintf("frame %d of family %d under a family %d path", index, fam, want))
		return false
	}
	res := ClassifyFrame(reader.Caps, frame)
	if index == 0 || res.Outcome != compat.OutcomeSupported {
		f.Family, f.Major, f.Minor = res.Family, res.Major, res.Minor
	}
	if res.Outcome != compat.OutcomeSupported {
		f.Outcome, f.Detail = res.Outcome, fmt.Sprintf("frame %d: %s", index, res.Detail)
		return false
	}
	if reader.MatchNormalStream && fam == compat.FamilyNormal && !reader.matches(f.Path, res.Stream) {
		f.Outcome, f.Detail = compat.OutcomeForeign, fmt.Sprintf("frame %d belongs to another stream", index)
		return false
	}
	if index > 0 && res.Major != f.Major {
		corrupt(f, fmt.Sprintf("frame %d major %d after major %d", index, res.Major, f.Major))
		return false
	}
	return true
}

// cutNormal reports whether head is the beginning of a normal frame of this build's major, as far as it goes.
func cutNormal(head []byte) bool {
	n := min(len(head), len(normalMagic))
	return string(head[:n]) == normalMagic[:n] && (len(head) < 10 || binary.BigEndian.Uint16(head[8:]) == record.NormalMajor)
}

// cutMark reports whether head is the beginning of a mark that a file of a stream can have, or nothing at all.
func cutMark(head []byte) bool {
	for mark := range privateMagics {
		if strings.HasPrefix(mark, string(head)) {
			return true
		}
	}
	return cutNormal(head)
}

func cutEnd(f *Finding) {
	f.Family, f.Outcome, f.Detail = compat.FamilyNormal, compat.OutcomeSupported, "it ends within its frame; its owner decides about it"
}

type formatError struct {
	msg  string
	cut  bool   // the file ends within a frame
	head []byte // what is there of its first bytes
}

func (e *formatError) Error() string { return e.msg }

func isFormatError(err error) bool {
	var fe *formatError
	return errors.As(err, &fe)
}

// nextFrame reads one complete frame. io.EOF means a clean end before any
// byte; a short frame, unknown magic or bad length is a *formatError.
func nextFrame(in io.Reader) ([]byte, error) {
	prefix := make([]byte, prefixBytes)
	n, err := io.ReadFull(in, prefix)
	if err == io.EOF {
		return nil, io.EOF
	}
	if err == io.ErrUnexpectedEOF {
		return nil, &formatError{msg: fmt.Sprintf("torn after %d bytes", n), cut: true, head: prefix[:n]}
	}
	if err != nil {
		return nil, err
	}
	var total uint64
	switch string(prefix[:8]) {
	case v1Magic:
		total = uint64(binary.BigEndian.Uint32(prefix[20:]))
	case normalMagic:
		total = uint64(binary.BigEndian.Uint32(prefix[16:]))
	default:
		return nil, &formatError{msg: fmt.Sprintf("unknown frame magic %q", prefix[:8])}
	}
	if total < prefixBytes+4 || total > record.MaxFrame {
		return nil, &formatError{msg: fmt.Sprintf("frame length %d", total)}
	}
	frame := make([]byte, total)
	copy(frame, prefix)
	if _, err := io.ReadFull(in, frame[prefixBytes:]); err != nil {
		if err == io.EOF || err == io.ErrUnexpectedEOF {
			return nil, &formatError{msg: "torn frame", cut: true, head: prefix}
		}
		return nil, err
	}
	return frame, nil
}

// The replica mirror retains the origin's identity and directory suffix.
func (r Reader) matches(name string, s record.OriginStream) bool {
	if s.Cluster != r.Cluster || s.Volume != r.Volume {
		return false
	}
	tree := "origin-v3"
	if s.Origin != r.Node {
		tree = "replica-v3"
	}
	dir := path.Dir(name)
	for _, candidate := range []string{segment.OriginDirectory(s), segment.SuffixEvidenceDirectory(s)} {
		if dir == "normal-journal/"+tree+strings.TrimPrefix(candidate, "origin-v3") {
			return true
		}
	}
	return false
}
