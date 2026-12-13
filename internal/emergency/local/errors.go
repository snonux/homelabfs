package local

import "errors"

var (
	// ErrConfig is an invalid Config.
	ErrConfig = errors.New("local: invalid configuration")
	// ErrFrame is a frame or object this journal does not store.
	ErrFrame = errors.New("local: frame refused")
	// ErrIncarnation is a frame or restart of another launch than the
	// journal's: a launch never writes under an earlier launch's identity.
	ErrIncarnation = errors.New("local: not this launch")
	// ErrSequence is a frame that is not the next of its stream.
	ErrSequence = errors.New("local: not the next sequence")
	// ErrUnprotected means the protection predicate does not hold yet.
	// Nothing was written and the journal is not gated.
	ErrUnprotected = errors.New("local: not locally durable")
	// ErrGated means a write, sync or witness publication failed in this
	// launch. Admission and completion stay closed until a restart; the
	// affected operations are uncertain.
	ErrGated = errors.New("local: gated after a local storage failure")
	// ErrNotDesignated means the boot gate did not decide
	// RECOVERING_EMERGENCY, or the Control is not an active emergency of
	// this node.
	ErrNotDesignated = errors.New("local: not the designated emergency launch")
	// ErrLineage means the Control, boot decision and witness disagree.
	ErrLineage = errors.New("local: conflicting emergency lineage")
	// ErrWitness means the protected witness is missing or corrupt.
	ErrWitness = errors.New("local: protected witness unavailable")
	// ErrManifest means the selected manifest is missing or another one.
	ErrManifest = errors.New("local: selected manifest unavailable")
	// ErrShortStream means the journal holds less than the witness names.
	ErrShortStream = errors.New("local: journal shorter than the protected witness")
	// ErrReplay means an intact stored frame cannot be replayed.
	ErrReplay = errors.New("local: replay failed")
	// ErrConflict is a second activation or two frames at one position.
	ErrConflict = errors.New("local: conflicting journal state")
)
