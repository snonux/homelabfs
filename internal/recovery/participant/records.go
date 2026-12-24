package participant

import (
	"encoding/binary"
	"unicode/utf8"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/recovery/fence"
)

const (
	recordMagic     = "HFSNFRQ\x00"
	completionMagic = "HFSNFCL\x00"

	// MaxCause bounds the cause of a detection record. Whoever writes the log
	// shortens a longer one: a refused record closes the gate for good.
	MaxCause = 1024
)

// EncodeRecord returns the exact bytes of one node-local P7 record.
func EncodeRecord(r fence.Record) ([]byte, error) {
	detected := r.Kind == fence.Detected
	switch {
	case r.Kind < fence.Detected || r.Kind > fence.Withdrawn || r.Ordinal == 0:
		return nil, corrupt("record kind or ordinal")
	case !r.Closure.Valid() || r.Authority == (record.Hash{}) || !validLaunch(r.Launch):
		return nil, corrupt("record identity")
	case detected != (r.Ref == 0) || r.Ref >= r.Ordinal:
		return nil, corrupt("record reference")
	case len(r.Cause) > MaxCause || !utf8.ValidString(r.Cause) || !detected && r.Cause != "":
		return nil, corrupt("record cause")
	}
	b := binary.BigEndian.AppendUint64([]byte{byte(r.Kind)}, r.Ordinal)
	b = append(append(b, r.Closure[:]...), r.Authority[:]...)
	b = appendBytes(appendLaunch(b, r.Launch), []byte(r.Cause))
	b = binary.BigEndian.AppendUint64(b, r.Ref)
	return seal(recordMagic, binary.BigEndian.AppendUint64(b, uint64(r.Time)))
}

// DecodeRecord accepts only bytes that EncodeRecord writes.
func DecodeRecord(b []byte) (fence.Record, error) {
	return decode(recordMagic, b, func(r *reader) fence.Record {
		return fence.Record{Kind: fence.RecordKind(r.u8()), Ordinal: r.u64(), Closure: r.uuid(), Authority: r.hash(),
			Launch: r.launch(), Cause: string(r.bytes()), Ref: r.u64(), Time: int64(r.u64())}
	}, EncodeRecord)
}

// EncodeCompletion returns the exact bytes of one FENCE_COMPLETED record. Its
// promise must be canonical and name the domain's predecessor. A cooperative
// close has no attestation, a fenced one no frontier.
func EncodeCompletion(c fence.Completion) ([]byte, error) {
	p, err := record.DecodeTransitionPromise(c.Promise)
	cooperative := c.Method == fence.Cooperative
	switch {
	case !c.Domain.Valid() || c.Ordinal == 0:
		return nil, corrupt("completion domain or ordinal")
	case err != nil || p.PredecessorAuthority != c.Domain.Predecessor:
		return nil, corrupt("completion promise")
	case !cooperative && c.Method != fence.Fenced || cooperative != (c.Ref == (record.Hash{})) || !cooperative && c.Frontier != 0:
		return nil, corrupt("completion method")
	}
	b := appendLaunch([]byte{byte(c.Domain.Kind)}, c.Domain.Launch)
	b = append(append(b, c.Domain.View[:]...), c.Domain.Predecessor[:]...)
	b = append(appendBytes(b, c.Promise), byte(c.Method))
	b = binary.BigEndian.AppendUint64(append(b, c.Ref[:]...), c.Frontier)
	return seal(completionMagic, binary.BigEndian.AppendUint64(b, c.Ordinal))
}

// DecodeCompletion accepts only bytes that EncodeCompletion writes.
func DecodeCompletion(b []byte) (fence.Completion, error) {
	return decode(completionMagic, b, func(r *reader) fence.Completion {
		return fence.Completion{
			Domain:  fence.Key{Kind: fence.Kind(r.u8()), Launch: r.launch(), View: r.uuid(), Predecessor: r.hash()},
			Promise: r.bytes(), Method: fence.Method(r.u8()), Ref: r.hash(), Frontier: r.u64(), Ordinal: r.u64()}
	}, EncodeCompletion)
}

func validLaunch(l record.Launch) bool { return l.Node.Valid() && l.Incarnation.Valid() }
