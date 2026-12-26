package record

// BarrierRequest asks the sequencer for an all-origin cut. Scope identifies
// file, data, directory or volume sync in that order. All cover the closure.
type BarrierRequest struct {
	Operation UUID
	Origin    OriginStream
	Scope     uint8 `wire:"enum=1:4"`
}

// BarrierCut is the exact body the origin must sync before sending DURABLE.
type BarrierCut struct {
	Operation UUID
	Body      NormalBarrier
}

// BarrierDone names the synced and retained frame. Only an empty cut or
// a refusal has no frame. A refusal always has a nonzero fsapi code.
type BarrierDone struct {
	Operation UUID
	Barrier   *NormalRef
	Code      uint16 `wire:"max=20"`
}
