package record

// Normal 3.2 loss recovery kind of the RC04 addendum (docs/spec/Normal-format.md,
// "Loss recovery record (RC04 addendum)"), implemented by RC17. Kind 19 is the
// number the recovery split reserved; it shares minor 2 with the RC05 kinds
// 32/33 (the spec's "new minor, shared with whatever kinds land in the same
// release"). The holes 16 and 20..31 stay unknown.
const NormalLossRecoveryKind uint16 = 19

// NormalNamespace is one typed identity namespace allocated by a normal-mode
// loss. Equality is over all three fields; Generation is the loss's fresh
// recovery generation, so a reissued Serial never repeats a namespace.
type NormalNamespace struct {
	Registry   UUID
	Generation UUID
	Serial     uint64 `wire:"min=1"`
}

// LossSuffix excludes every frame of Stream with a sequence above After from
// the new lineage.
type LossSuffix struct {
	Stream OriginStream
	After  uint64
}

// PreservedCopy names one holder's preserved old stream copy: its durable
// prefix (Through, Last) and Manifest, the SHA-256 of the preserved tree's
// file-hash manifest. Last is present exactly when Through > 0.
type PreservedCopy struct {
	Holder   Launch
	Stream   OriginStream
	Through  uint64
	Last     *NormalRef
	Manifest Hash
}

// NormalLossRecovery is kind 19: the record a new A writes directly after the
// first OriginOpen of its new-generation stream when an approved accept-loss
// starts a new recovery generation. It binds the predecessor authorities, the
// loss cut, the baselines, the excluded suffixes, the known uncertain grants
// (never exhaustive), the new identity namespace, the preserved copies, the
// exclusion attestations and the evidence, plan, approval and reservation
// digests. It never marks an excluded COMMIT as ABORT. Encoding it proves
// neither the approval, the exclusion nor the preservation: the RC17 machine
// verifies those.
type NormalLossRecovery struct {
	Transition, Closure, NewGeneration UUID
	Predecessors                       []Hash       `wire:"min=1,max=4096,sort"`
	Cuts                               []NormalCut  `wire:"min=1,max=64,sort"`
	Baselines                          []Hash       `wire:"max=64,sort"`
	Excluded                           []LossSuffix `wire:"max=4096,sort"`
	Uncertain                          []NormalRef  `wire:"max=4096,sort"`
	UnknownOutcomes                    uint8        `wire:"enum=1:1"`
	Namespace                          NormalNamespace
	Preserved                          []PreservedCopy `wire:"min=1,max=4096,sort"`
	Exclusions                         []Hash          `wire:"min=1,max=4096,sort"`
	Evidence, Plan, Approval           Hash
	Reservation                        Hash
}
