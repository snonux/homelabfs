package snapshot

import (
	"strings"

	"git.buetow.org/homelabfs/internal/journal/record"
)

const maxSnapshotName = 512

var (
	barrierKinds = []uint16{BarrierKind}
	ackKinds     = []uint16{HoldAckKind}
	releaseKinds = []uint16{ReleaseKind}
)

// EncodeBarrier validates v and returns its kind 24 payload bytes.
func EncodeBarrier(v Barrier) ([]byte, error) {
	if err := validateBarrier(v); err != nil {
		return nil, err
	}
	e := &enc{}
	e.uuid(v.Closure)
	e.uuid(v.Set)
	e.u8(uint8(v.Phase))
	e.present(v.Previous != nil)
	if v.Previous != nil {
		e.ref(*v.Previous, barrierKinds)
	}
	for _, h := range []record.Hash{v.Request, v.Allowlist, v.Plan, v.Authority} {
		e.hash(h)
	}
	e.u32(v.GateMS)
	e.u32(v.CutMS)
	e.u32(v.HoldMS)
	e.present(v.Checkpoint != nil)
	if v.Checkpoint != nil {
		e.hash(*v.Checkpoint)
	}
	e.count(len(v.Cuts), MaxCuts)
	for _, c := range v.Cuts {
		b, err := encodeCut(c)
		e.fail(err)
		e.raw(b)
	}
	encodeFloors(e, v.Floors)
	e.count(len(v.Acks), MaxAcks)
	for _, a := range v.Acks {
		e.ref(a, ackKinds)
	}
	e.u8(uint8(v.Reason))
	return e.b, e.err
}

// DecodeBarrier decodes and validates exact kind 24 payload bytes.
func DecodeBarrier(b []byte) (Barrier, error) {
	d := &dec{b: b}
	var v Barrier
	v.Closure, v.Set = d.uuid(), d.uuid()
	v.Phase = Phase(d.u8())
	if d.present() {
		v.Previous = ptrTo(d.ref(barrierKinds))
	}
	v.Request, v.Allowlist, v.Plan, v.Authority = d.hash(), d.hash(), d.hash(), d.hash()
	v.GateMS, v.CutMS, v.HoldMS = d.u32(), d.u32(), d.u32()
	if d.present() {
		v.Checkpoint = ptrTo(d.hash())
	}
	if n := d.count(MaxCuts, cutSize); n > 0 {
		v.Cuts = make([]record.NormalCut, n)
		for i := range v.Cuts {
			c, err := decodeCut(d.take(cutSize))
			d.fail(err)
			v.Cuts[i] = c
		}
	}
	v.Floors = decodeFloors(d)
	if n := d.count(MaxAcks, refSize); n > 0 {
		v.Acks = make([]record.NormalRef, n)
		for i := range v.Acks {
			v.Acks[i] = d.ref(ackKinds)
		}
	}
	v.Reason = Reason(d.u8())
	if err := d.end(); err != nil {
		return Barrier{}, err
	}
	return v, validateBarrier(v)
}

func validateBarrier(v Barrier) error {
	if v.Phase < PhaseRequested || v.Phase > PhaseAborted {
		return bad("unknown barrier phase %d", v.Phase)
	}
	if (v.Previous == nil) != (v.Phase == PhaseRequested) {
		return bad("Previous is absent exactly for REQUESTED")
	}
	if v.Previous != nil && v.Previous.Kind != BarrierKind {
		return bad("Previous names kind %d", v.Previous.Kind)
	}
	if v.GateMS == 0 || v.GateMS > MaxGateMS || v.CutMS == 0 || v.CutMS > MaxCutMS || v.HoldMS == 0 || v.HoldMS > MaxHoldMS {
		return bad("deadline outside 1..cap")
	}
	if v.Reason > ReasonRestart {
		return bad("reason %d above 7", v.Reason)
	}
	isCut := v.Phase == PhaseCut
	if (v.Checkpoint != nil) != isCut || (len(v.Cuts) > 0) != isCut || (len(v.Floors) > 0) != isCut {
		return bad("Checkpoint, Cuts and Floors are present exactly on CUT")
	}
	if (len(v.Acks) > 0) != (v.Phase == PhaseReleased) {
		return bad("Acks are present exactly on RELEASED")
	}
	if (v.Reason != ReasonNone) != (v.Phase == PhaseAborted) {
		return bad("a reason is present exactly on ABORTED")
	}
	var cuts, floors, acks [][]byte
	for _, c := range v.Cuts {
		cuts = append(cuts, c.Volume[:])
	}
	for _, f := range v.Floors {
		if f.Floor == 0 {
			return bad("floor 0")
		}
		floors = append(floors, streamKey(f.Stream))
	}
	for _, a := range v.Acks {
		if a.Kind != HoldAckKind {
			return bad("ack names kind %d", a.Kind)
		}
		acks = append(acks, refKey(a))
	}
	return firstErr(sortedUnique("cuts", cuts), sortedUnique("floors", floors), sortedUnique("acks", acks))
}

func encodeFloors(e *enc, fs []Floor) {
	e.count(len(fs), MaxFloors)
	for _, f := range fs {
		encodeStream(e, f.Stream)
		e.u64(f.Floor)
	}
}

func decodeFloors(d *dec) []Floor {
	n := d.count(MaxFloors, 104+8)
	if n == 0 {
		return nil
	}
	out := make([]Floor, n)
	for i := range out {
		out[i] = Floor{Stream: decodeStream(d), Floor: d.u64()}
	}
	return out
}

func validFloors(what string, fs []Floor) error {
	var keys [][]byte
	for _, f := range fs {
		if f.Floor == 0 {
			return bad("%s: floor 0", what)
		}
		keys = append(keys, streamKey(f.Stream))
	}
	return sortedUnique(what, keys)
}

// EncodeHoldAck validates v and returns its kind 25 payload bytes.
func EncodeHoldAck(v HoldAck) ([]byte, error) {
	if err := validateHoldAck(v); err != nil {
		return nil, err
	}
	e := &enc{}
	e.uuid(v.Closure)
	e.uuid(v.Set)
	e.uuid(v.Node)
	e.ref(v.Barrier, barrierKinds)
	e.str(v.Dataset, checkDataset)
	e.u64(v.DatasetGUID)
	e.str(v.Snapshot, checkBounded(maxSnapshotName))
	e.u64(v.SnapshotGUID)
	e.u64(v.CreateTXG)
	e.str(v.HoldTag, checkBounded(255))
	e.str(v.Holder, checkBounded(255))
	e.count(len(v.Children), MaxChildren)
	for _, c := range v.Children {
		e.str(c.Dataset, checkDataset)
		e.u64(c.DatasetGUID)
		e.u64(c.SnapshotGUID)
	}
	e.hash(v.Entry)
	return e.b, e.err
}

// DecodeHoldAck decodes and validates exact kind 25 payload bytes.
func DecodeHoldAck(b []byte) (HoldAck, error) {
	d := &dec{b: b}
	var v HoldAck
	v.Closure, v.Set, v.Node = d.uuid(), d.uuid(), d.uuid()
	v.Barrier = d.ref(barrierKinds)
	v.Dataset = d.str()
	v.DatasetGUID = d.u64()
	v.Snapshot = d.str()
	v.SnapshotGUID, v.CreateTXG = d.u64(), d.u64()
	v.HoldTag, v.Holder = d.str(), d.str()
	if n := d.count(MaxChildren, 4+16); n > 0 {
		v.Children = make([]Child, n)
		for i := range v.Children {
			v.Children[i] = Child{Dataset: d.str(), DatasetGUID: d.u64(), SnapshotGUID: d.u64()}
		}
	}
	v.Entry = d.hash()
	if err := d.end(); err != nil {
		return HoldAck{}, err
	}
	return v, validateHoldAck(v)
}

func validateHoldAck(v HoldAck) error {
	if v.Barrier.Kind != BarrierKind {
		return bad("hold-ack Barrier names kind %d", v.Barrier.Kind)
	}
	err := firstErr(checkDataset(v.Dataset), checkBounded(255)(v.HoldTag), checkBounded(255)(v.Holder),
		checkBounded(maxSnapshotName)(v.Snapshot))
	if err != nil {
		return err
	}
	if v.Snapshot != v.Dataset+"@"+v.HoldTag {
		return bad("Snapshot is not Dataset@HoldTag")
	}
	var keys [][]byte
	for _, c := range v.Children {
		if err := checkDataset(c.Dataset); err != nil {
			return err
		}
		keys = append(keys, []byte(c.Dataset))
	}
	return sortedUnique("children", keys)
}

// EncodeRelease validates v and returns its kind 26 payload bytes.
func EncodeRelease(v BackupRelease) ([]byte, error) {
	if err := validateRelease(v); err != nil {
		return nil, err
	}
	e := &enc{}
	e.uuid(v.Closure)
	e.uuid(v.Set)
	e.u8(uint8(v.Mode))
	e.ref(v.Barrier, barrierKinds)
	e.present(v.SetDigest != nil)
	if v.SetDigest != nil {
		e.hash(*v.SetDigest)
	}
	e.present(v.Inventory != nil)
	if v.Inventory != nil {
		e.u64(v.Inventory.Sequence)
		e.hash(v.Inventory.Digest)
	}
	encodeFloors(e, v.Released)
	encodeFloors(e, v.Installed)
	e.present(v.Approval != nil)
	if v.Approval != nil {
		e.hash(*v.Approval)
	}
	e.present(v.Previous != nil)
	if v.Previous != nil {
		e.ref(*v.Previous, releaseKinds)
	}
	return e.b, e.err
}

// DecodeRelease decodes and validates exact kind 26 payload bytes.
func DecodeRelease(b []byte) (BackupRelease, error) {
	d := &dec{b: b}
	var v BackupRelease
	v.Closure, v.Set = d.uuid(), d.uuid()
	v.Mode = Mode(d.u8())
	v.Barrier = d.ref(barrierKinds)
	if d.present() {
		v.SetDigest = ptrTo(d.hash())
	}
	if d.present() {
		v.Inventory = &InventoryRef{Sequence: d.u64(), Digest: d.hash()}
	}
	v.Released = decodeFloors(d)
	v.Installed = decodeFloors(d)
	if d.present() {
		v.Approval = ptrTo(d.hash())
	}
	if d.present() {
		v.Previous = ptrTo(d.ref(releaseKinds))
	}
	if err := d.end(); err != nil {
		return BackupRelease{}, err
	}
	return v, validateRelease(v)
}

func validateRelease(v BackupRelease) error {
	if v.Barrier.Kind != BarrierKind {
		return bad("release Barrier names kind %d", v.Barrier.Kind)
	}
	if v.Inventory != nil && v.Inventory.Sequence == 0 {
		return bad("inventory sequence 0")
	}
	if err := firstErr(validFloors("released", v.Released), validFloors("installed", v.Installed)); err != nil {
		return err
	}
	if v.Previous != nil && v.Previous.Kind != ReleaseKind {
		return bad("release Previous names kind %d", v.Previous.Kind)
	}
	var ok bool
	switch v.Mode {
	case ModeReplace:
		ok = v.SetDigest != nil && v.Inventory != nil && len(v.Installed) > 0 && floorsEqual(v.Installed, v.Released) &&
			v.Approval == nil && v.Previous == nil
	case ModeDiscard:
		ok = v.Approval != nil && v.SetDigest == nil && len(v.Installed) == 0 && v.Previous == nil
	case ModeRetire:
		ok = v.Previous != nil && v.Approval != nil && len(v.Installed) == 0
	default:
		return bad("unknown release mode %d", v.Mode)
	}
	if !ok {
		return bad("release mode %d field rules", v.Mode)
	}
	return nil
}

func floorsEqual(a, b []Floor) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

// checkDataset applies the allowlist dataset name rule: 1..255 bytes, no
// '@', '#' or NUL.
func checkDataset(s string) error {
	if len(s) == 0 || len(s) > 255 || strings.ContainsAny(s, "@#\x00") {
		return bad("dataset name %q", s)
	}
	return nil
}

func checkBounded(n int) func(string) error {
	return func(s string) error {
		if len(s) == 0 || len(s) > n || strings.ContainsRune(s, 0) {
			return bad("string length/NUL")
		}
		return nil
	}
}

func firstErr(errs ...error) error {
	for _, err := range errs {
		if err != nil {
			return err
		}
	}
	return nil
}

func ptrTo[T any](v T) *T { return &v }
