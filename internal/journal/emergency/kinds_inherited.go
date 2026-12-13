package emergency

import (
	"reflect"

	"git.buetow.org/homelabfs/internal/journal/record"
)

// Journal record kinds that the 2.x frame codec treats specially
// (Emergency-format.md l.159-196, D5, D7).
const (
	RecordMutation         uint16 = 2
	RecordCommit           uint16 = 3
	RecordOrdinaryResult   uint16 = 9
	RecordSession          uint16 = 16
	RecordRequestClaim     uint16 = 17
	RecordSessionRetire    uint16 = 20
	RecordSessionClose     uint16 = 21
	RecordDecision         uint16 = 36
	RecordPromise          uint16 = 48
	RecordAccept           uint16 = 49
	RecordTailReport       uint16 = 50
	RecordRecoverySelect   uint16 = 51
	RecordConfiguration    uint16 = 53
	RecordLossRecovery     uint16 = 54
	RecordCheckpointAccept uint16 = 64
	RecordRetention        uint16 = 65
	RecordSegmentOpen      uint16 = 67
	RecordSegmentSeal      uint16 = 68
	RecordECommit          uint16 = 128
	RecordEDecision        uint16 = 129
	RecordEProtect         uint16 = 130
	RecordEImport          uint16 = 131
	RecordECheckpoint      uint16 = 132
	RecordModeInstall      uint16 = 133
)

// Payload modes of a nonstructural 2.x frame (l.131-133).
const (
	ModeNormal    uint8 = 1
	ModeEmergency uint8 = 2
)

// inheritedTypes maps each inherited kind to its exact v1 body type. T
// (l.141-158) is applied to these types by the walker in frame_t.go. The set
// is exactly 1..9, 16..22, 32..38, 48..55, 64..68 (l.160-162).
var inheritedTypes = map[uint16]reflect.Type{
	1: reflect.TypeFor[record.VolumeInit](), 2: reflect.TypeFor[record.Mutation](),
	3: reflect.TypeFor[record.Commit](), 4: reflect.TypeFor[record.Barrier](),
	5: reflect.TypeFor[record.HandlePin](), 6: reflect.TypeFor[record.HandleRelease](),
	7: reflect.TypeFor[record.Reclaim](), 8: reflect.TypeFor[record.Pin](),
	9: reflect.TypeFor[record.OrdinaryResult](), 16: reflect.TypeFor[record.Session](),
	17: reflect.TypeFor[record.RequestClaim](), 18: reflect.TypeFor[record.RequestBind](),
	19: reflect.TypeFor[record.RequestResult](), 20: reflect.TypeFor[record.SessionRetire](),
	21: reflect.TypeFor[record.SessionClose](), 22: reflect.TypeFor[record.AnchorRetire](),
	32: reflect.TypeFor[record.Affinity](), 33: reflect.TypeFor[record.Begin](),
	34: reflect.TypeFor[record.TxAnchor](), 35: reflect.TypeFor[record.Prepared](),
	36: reflect.TypeFor[record.Decision](), 37: reflect.TypeFor[record.Install](),
	38: reflect.TypeFor[record.Complete](), 48: reflect.TypeFor[record.Promise](),
	49: reflect.TypeFor[record.Accept](), 50: reflect.TypeFor[record.TailReport](),
	51: reflect.TypeFor[record.RecoverySelect](), 52: reflect.TypeFor[record.Fence](),
	53: reflect.TypeFor[record.Configuration](), 54: reflect.TypeFor[record.LossRecovery](),
	55: reflect.TypeFor[record.ViewBarrier](), 64: reflect.TypeFor[record.CheckpointAccept](),
	65: reflect.TypeFor[record.Retention](), 66: reflect.TypeFor[record.ReplicaProgress](),
	67: reflect.TypeFor[record.SegmentOpen](), 68: reflect.TypeFor[record.SegmentSeal](),
}

// inheritedKind returns the inherited kind of a v1 body type, or 0.
func inheritedKind(t reflect.Type) uint16 {
	for k, v := range inheritedTypes {
		if v == t {
			return k
		}
	}
	return 0
}

// structural reports whether kind is SEGMENT_OPEN or SEGMENT_SEAL, which
// carry no mode/authority prefix (l.134-137).
func structural(kind uint16) bool {
	return kind == RecordSegmentOpen || kind == RecordSegmentSeal
}

// normalOnly reports the inherited kinds that 2.0 restricts to payload mode
// NORMAL (l.170-172, D5 adds CHECKPOINT_ACCEPT). In 2.1 they are invalid.
func normalOnly(kind uint16) bool {
	switch kind {
	case RecordCommit, RecordDecision, RecordPromise, RecordAccept, RecordTailReport,
		RecordRecoverySelect, RecordCheckpointAccept:
		return true
	}
	return false
}

// identityPrefixed reports the kinds whose v2 body is identity:RequestID2
// followed by T(body) (l.165-168).
func identityPrefixed(kind uint16) bool {
	return kind == RecordSession || kind == RecordSessionRetire || kind == RecordSessionClose
}

// kindAllowed applies the kind/mode table of a minor. Structural kinds have
// mode 0. Kind 54 is old evidence only and never a v2 frame (l.169-170;
// decided 2026-12-13 under the owner's delegation; the owner may override).
func kindAllowed(kind uint16, mode uint8, minor uint16) error {
	if structural(kind) {
		return nil
	}
	if mode != ModeNormal && mode != ModeEmergency {
		return errorf(ErrUnsupportedTag, "payload mode %d", mode)
	}
	if minor == Minor21 && mode != ModeEmergency {
		return errorf(ErrUnsupportedTag, "payload mode %d in 2.1", mode)
	}
	if kind == RecordLossRecovery {
		return errorf(ErrUnknownKind, "record kind 54 is not a v2 frame")
	}
	switch {
	case kind == RecordModeInstall:
		want := ModeNormal
		if minor == Minor21 {
			want = ModeEmergency
		}
		if mode != want {
			return errorf(ErrModeConfusion, "MODE_INSTALL in payload mode %d", mode)
		}
	case kind >= RecordECommit && kind <= RecordECheckpoint:
		if mode != ModeEmergency {
			return errorf(ErrModeConfusion, "emergency kind %d in payload mode %d", kind, mode)
		}
	case normalOnly(kind):
		if minor == Minor21 {
			return errorf(ErrUnknownKind, "record kind %d is invalid in 2.1", kind)
		}
		if mode != ModeNormal {
			return errorf(ErrModeConfusion, "normal-only kind %d in payload mode %d", kind, mode)
		}
	}
	return nil
}

// knownKind reports whether a 2.x frame may carry kind at all.
func knownKind(kind uint16) bool {
	_, inherited := inheritedTypes[kind]
	return inherited || kind >= RecordECommit && kind <= RecordModeInstall
}
