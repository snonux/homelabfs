package fsservice

import (
	"bytes"
	"cmp"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"math/rand/v2"
	"slices"
	"strings"
	"testing"

	"git.buetow.org/homelabfs/internal/admission"
	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/logicalview"
	"git.buetow.org/homelabfs/internal/storage"
)

// Independent review of task 9d5, slice 6c3, question 2: with the key off nothing may
// decide differently. This file uses only what main had before the slice (4ae66b9f), so
// it runs there too; r9TranscriptOfMain is what it gave there.
const r9TranscriptOfMain = "76a184d06ff217ef8e0106478280831d58e5356b591089f72f4233c5e04ac8cb"

// r9Errno is the code of an error, or what kind of other error it is.
func r9Errno(err error) string {
	var code fsapi.Errno
	switch {
	case err == nil:
		return "ok"
	case errors.As(err, &code):
		return fmt.Sprint(uint16(code))
	}
	return "other"
}

// r9State is the whole state of the view, with every vector in order.
func (f *logicalFixture) r9State() (logicalview.RecoveryState, string) {
	f.t.Helper()
	var raw bytes.Buffer
	var state logicalview.RecoveryState
	if err := errors.Join(f.view.WriteRecovery(f.t.Context(), &raw), json.Unmarshal(raw.Bytes(), &state)); err != nil {
		f.t.Fatal(err)
	}
	object := func(a, b fsapi.ObjectID) int {
		return cmp.Or(bytes.Compare(a.Home[:], b.Home[:]), bytes.Compare(a.Allocation[:], b.Allocation[:]))
	}
	slices.SortFunc(state.Claims, func(a, b logicalview.Claim) int { return bytes.Compare(a.Stage.Claim[:], b.Stage.Claim[:]) })
	slices.SortFunc(state.Identities, func(a, b logicalview.RecoveryIdentity) int { return bytes.Compare(a.ID[:], b.ID[:]) })
	slices.SortFunc(state.Allocations, func(a, b logicalview.RecoveryAllocation) int { return object(a.Object, b.Object) })
	slices.SortFunc(state.Used, object)
	all, err := json.Marshal(state)
	if err != nil {
		f.t.Fatal(err)
	}
	return state, string(all)
}

// r9Stage is the candidate of p for slot serial, without dependencies.
func (f *logicalFixture) r9Stage(p Planned) logicalview.Stage {
	f.t.Helper()
	a := f.config.Authority
	hash, err := record.NormalAuthorityHash(a)
	if err != nil {
		f.t.Fatal(err)
	}
	serial := uint64(1)
	if p.Cut != nil {
		serial = p.Cut.Slot.Serial + 1
	}
	s := f.local.c.Stream
	return logicalview.Stage{Slot: record.OrderedSlot{Authority: hash, Sequencer: a.Sequencer, Serial: serial}, Previous: p.Cut,
		Origin:       record.OriginStream{Cluster: a.Cluster, Volume: f.local.c.Storage.Volume, Generation: s.Generation, Configuration: s.Configuration, Epoch: 1, Origin: uid(6), Journal: uid(606)},
		OriginLaunch: a.Sequencer, Recipient: a.OwnerPartner, Claim: p.Claim, Intent: p.Intent, Operations: []storage.Operation{p.Operation}}
}

// r9Restore replaces the view by one restored from state after change.
func (f *logicalFixture) r9Restore(state logicalview.RecoveryState) error {
	f.t.Helper()
	var raw bytes.Buffer
	budget, err := admission.New(logicalBudget())
	if err = errors.Join(err, json.NewEncoder(&raw).Encode(state)); err != nil {
		f.t.Fatal(err)
	}
	config := f.config
	config.Budget = budget
	view, err := logicalview.Restore(f.t.Context(), config, &raw, []byte("verified full source recovery"))
	if err == nil {
		f.view, f.planner.config.View = view, view
	}
	return err
}

// Seeded requests with few IDs, objects and names, so that all of them meet again: plans
// that are dropped, refused, declined and published, retirements, reservations without a
// plan, and restores, whole and broken. The transcript has each answer and each state.
func r9Transcript(t *testing.T, seed uint64) (out []string) {
	rng := rand.New(rand.NewPCG(seed, 63))
	f := newLogicalFixture(t)
	// The fixture's own baseline has a file with a random ID.
	empty := setup(t, "sim")
	empty.start()
	root0, err := empty.service.applied.Store.Capture(t.Context(), 1<<20)
	if err != nil {
		t.Fatal(err)
	}
	f.config.Baseline = []storage.Snapshot{root0}
	f.config.Limits.Identities = 24 + int(seed)
	budget, err := admission.New(logicalBudget())
	if err != nil {
		t.Fatal(err)
	}
	f.config.Budget = budget
	if f.view, err = logicalview.New(t.Context(), f.config); err != nil {
		t.Fatal(err)
	}
	f.planner.config.View = f.view
	note := func(what string, err error) {
		_, state := f.r9State()
		out = append(out, what+" "+r9Errno(err)+"\n"+state)
	}
	root, volume := f.local.c.Storage.Root, f.local.c.Storage.Volume
	var made []fsapi.ObjectID
	for range 90 {
		claim := uid(2000 + rng.Uint64N(40))
		object := fsapi.ObjectID{Home: volume, Allocation: uid(3000 + rng.Uint64N(20))}
		switch step := rng.IntN(20); {
		case step == 0:
			if rng.IntN(2) == 0 {
				object = fsapi.ObjectID{}
			}
			note("reserve", f.view.ReserveIdentity(t.Context(), claim, object))
		case step == 1:
			state, _ := f.r9State()
			note("restore", f.r9Restore(state))
		case step == 2:
			state, _ := f.r9State()
			what := rng.IntN(5)
			switch {
			case what == 0 && len(state.Identities) > 0:
				state.Identities[rng.IntN(len(state.Identities))].State = uint8(rng.IntN(5))
			case what == 1 && len(state.Identities) > 0:
				state.Identities = state.Identities[1:]
			case what == 2:
				state.Used = state.Used[1:]
			case what == 3 && len(state.Allocations) > 0:
				state.Allocations = append(state.Allocations, state.Allocations[0])
			default:
				state.Used = append(state.Used, state.Used[0])
			}
			note(fmt.Sprint("broken restore ", what), f.r9Restore(state))
		case step == 3:
			state, _ := f.r9State()
			if len(state.Claims) == 0 {
				continue
			}
			oldest := slices.MinFunc(state.Claims, func(a, b logicalview.Claim) int { return cmp.Compare(a.Stage.Slot.Serial, b.Stage.Slot.Serial) })
			proof := []byte("verified durable replacement")
			cut := oldest.Evidence.Selected
			note("retire", errors.Join(f.view.MarkBacking(t.Context(), cut, false, proof), f.view.MarkBacking(t.Context(), cut, true, proof),
				f.view.Retire(t.Context(), cut, []fsapi.UUID{oldest.Stage.Claim}, proof)))
		default:
			c := fsapi.Command{Operation: fsapi.Create, Mount: volume, Parent: root, Name: fmt.Sprint("n", rng.IntN(8)), Mode: 0o600, Flags: fsapi.OpenFlags{Access: fsapi.ReadWrite, Create: true, Exclusive: true}}
			switch rng.IntN(4) {
			case 0:
				c, object = fsapi.Command{Operation: fsapi.Unlink, Mount: volume, Parent: root, Name: c.Name}, fsapi.ObjectID{}
			case 1:
				if len(made) > 0 {
					c, object = fsapi.Command{Operation: fsapi.Truncate, Mount: volume, Object: made[rng.IntN(len(made))], Size: int64(rng.IntN(50))}, fsapi.ObjectID{}
				}
			}
			o := f.observation()
			p, err := f.planner.Plan(t.Context(), o, logicalCred(), c, claim, object)
			err = errors.Join(err, o.Close())
			note(fmt.Sprint("plan ", c.Operation), err)
			if err != nil || rng.IntN(5) == 0 {
				continue // the plan is dropped
			}
			g := f.r9Stage(p)
			switch rng.IntN(12) {
			case 0:
				g.Claim = uid(2000 + rng.Uint64N(40))
				g.Operations[0].ID = g.Claim // another operation takes the object
			case 1:
				f.verifier.fail = logicalview.Candidate
			}
			digest, err := f.view.Stage(t.Context(), g)
			f.verifier.fail = 0
			note("stage", err)
			if err != nil {
				continue
			}
			if g.Claim != p.Claim {
				p.Claim = g.Claim
			}
			declined := rng.IntN(6) == 0
			e := f.protect(p, g, digest, declined)
			note(fmt.Sprint("publish ", declined), errors.Join(f.view.Select(t.Context(), e), f.view.Publish(t.Context(), e)))
			if c.Operation == fsapi.Create && !declined {
				made = append(made, object)
			}
		}
	}
	return out
}

// Twelve seeds gave the same on main and with the slice; three are kept, for the time.
func TestR9d56c3KeyOffDecidesAsBefore(t *testing.T) {
	sum, counts := sha256.New(), map[string]int{}
	for seed := range uint64(3) {
		for _, line := range r9Transcript(t, seed) {
			answer, _, _ := strings.Cut(line, "\n")
			counts[answer]++
			_, _ = fmt.Fprintln(sum, seed, line)
		}
	}
	var lines []string
	for what, n := range counts {
		lines = append(lines, fmt.Sprintf("%s: %d", what, n))
	}
	slices.Sort(lines)
	t.Logf("%q", lines)
	if got := fmt.Sprintf("%x", sum.Sum(nil)); got != r9TranscriptOfMain {
		t.Fatalf("the transcript is %s, on main %s", got, r9TranscriptOfMain)
	}
}
