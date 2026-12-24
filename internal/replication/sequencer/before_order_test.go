package sequencer_test

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
)

// recordEnv names a file to write the transcript to. It is for the commit before a
// change of the order; afterwards the file in testdata only is read.
const recordEnv = "HFS_RECORD_ORDER"

// transcript is what a Machine without runs lets anybody see: events, replies,
// errors, every message and every frame of its own stream.
type transcript struct {
	t   *testing.T
	f   *fixture
	out strings.Builder
	// how much of the network and of the ledger is written already
	sent, barriers, dones, refs int
}

func (s *transcript) line(what string, value any) {
	s.t.Helper()
	raw, err := json.Marshal(value)
	if err != nil {
		s.t.Fatal(err)
	}
	if len(raw) > 100 { // the sum says as much, and the file stays small
		raw = fmt.Appendf(nil, "%d bytes, SHA-256 %x", len(raw), sha256.Sum256(raw))
	}
	fmt.Fprintf(&s.out, "%s %s\n", what, raw)
}

// did writes one call with its answer, what it sent and wrote, and the state.
func (s *transcript) did(call string, answer any, err error) {
	s.t.Helper()
	s.line("call "+call, answer)
	if err != nil {
		fmt.Fprintf(&s.out, "  error %s\n", err)
	}
	for _, m := range s.f.net.sent[s.sent:] {
		s.line("  sent "+m.kind, map[string]any{"to": m.to, "frame": sha256.Sum256(m.frame), "bytes": len(m.frame), "reply": m.reply, "published": m.pub})
	}
	s.sent = len(s.f.net.sent)
	for _, m := range s.f.net.barriers[s.barriers:] {
		s.line("  barrier", map[string]any{"to": m.to, "operation": m.operation, "body": m.body})
	}
	s.barriers = len(s.f.net.barriers)
	for _, m := range s.f.net.dones[s.dones:] {
		s.line("  done", map[string]any{"to": m.to, "done": m.done})
	}
	s.dones = len(s.f.net.dones)
	for _, ref := range s.f.ledger.refs[s.refs:] {
		s.line("  wrote", ref)
	}
	s.refs = len(s.f.ledger.refs)
	holder, open := s.f.machine.Holder()
	s.line("  state", map[string]any{"holder": holder, "open": open, "quiescent": s.f.machine.Quiescent(), "between": s.f.machine.Between(), "covered": s.f.machine.Coverage(), "next": s.f.aNext()})
}

func (s *transcript) step() {
	s.t.Helper()
	e, err := s.f.machine.Step(s.t.Context())
	s.did(fmt.Sprintf("step gives kind %d, code %d, serial %d", e.Kind, e.Code, e.Slot.Serial), e, err)
}

// slot steps and carries the grant of l to its end, with every message sent twice.
func (s *transcript) slot(l record.Launch, commit bool) {
	s.t.Helper()
	m, ctx := s.f.machine, s.t.Context()
	s.step()
	s.did("resend", nil, m.Resend(ctx))
	o := s.f.origin(l)
	o.stage()
	choice := o.choose(commit)
	s.did("choose", nil, m.Choose(ctx, choice))
	s.did("choose again", nil, m.Choose(ctx, choice))
	s.step()
	s.did("resend", nil, m.Resend(ctx))
	protected := o.protect()
	s.did("protect", nil, m.Protect(ctx, protected))
	s.did("protect again", nil, m.Protect(ctx, protected))
	transfer, err := m.ExportTransfer(ctx)
	s.did("export", transfer, err)
}

// part runs one part of the history over its own fixture.
func (s *transcript) part(name string, run func()) {
	s.t.Helper()
	s.f, s.sent, s.barriers, s.dones, s.refs = newFixture(s.t), 0, 0, 0, 0
	fmt.Fprintf(&s.out, "== %s\n", name)
	run()
}

func truncate(size int64) fsapi.Command {
	return fsapi.Command{Operation: fsapi.Truncate, Object: file, Size: size}
}

func (s *transcript) mixed() {
	f, ctx := s.f, s.t.Context()
	s.step()
	op := f.submitBarrier(launchO1, 1) // without a cut
	s.step()
	h := f.appendHandle()
	f.submit(launchO1, 2, fsapi.Command{Operation: fsapi.Write, Handle: h, Data: []byte("ab")})
	s.slot(launchO1, true) // M is A
	f.submit(launchA, 3, truncate(5))
	s.slot(launchA, true) // M is B
	f.submit(launchO2, 4, truncate(1))
	s.slot(launchO2, false) // DECLINE
	missing := truncate(1)
	missing.Object.Allocation = uid(99)
	f.submit(launchO2, 5, missing)
	s.step() // refused
	f.submit(launchO1, 6, truncate(4))
	f.submit(launchO2, 7, truncate(3))
	op = f.submitBarrier(launchO1, 8)
	s.slot(launchO1, true)
	s.did("cancel queued", f.machine.Cancel(f.stream(launchO2.Node), uid(107)), nil)
	s.step() // the barrier with a cut
	s.did("resend", nil, f.machine.Resend(ctx))
	f.submit(launchO2, 9, truncate(2))
	s.step() // waits for the barrier
	_, err := f.machine.ExportTransfer(ctx)
	s.did("export", nil, err)
	s.did("complete barrier", nil, f.machine.CompleteBarrier(ctx, f.origin(launchO1).barrier(op)))
	s.step()
	s.did("cancel granted", f.machine.Cancel(f.stream(launchO2.Node), uid(109)), nil)
	f.submit(launchO1, 10, truncate(6))
	s.did("deny queued", nil, f.machine.DenyQueued(ctx, fsapi.Unavailable))
	f.origin(launchO2).complete(true)
	s.did("completed", nil, nil)
	f.net.fail = true
	f.submit(launchA, 11, truncate(7))
	s.step()
	f.net.fail = false
	s.slot(launchA, true)
}

func (s *transcript) fullStream() {
	f := s.f
	source := &fullSource{full: true}
	f.shared = newAllocator(s.t, f, source)
	f.rebuildMachine(f.shared)
	f.submit(launchO1, 1, truncate(3))
	s.step()
	s.step()
	denied, err := f.machine.DenyWaiting(s.t.Context())
	s.did("deny waiting", denied, err)
	f.submit(launchO1, 2, truncate(3))
	s.step()
	source.full = false
	s.step()
	f.origin(launchO1).complete(true)
	s.did("completed", nil, nil)
}

func (s *transcript) poisoned() {
	f := s.f
	f.submit(launchO1, 1, truncate(3))
	s.slot(launchO1, true)
	f.ledger.fail = true
	f.submit(launchO1, 2, truncate(4))
	s.step()
	f.ledger.fail = false
	s.step()
	_, err := f.machine.ExportTransfer(s.t.Context())
	s.did("export", nil, err)
}

func (s *transcript) restarted() {
	f := s.f
	f.submit(launchO1, 1, truncate(3))
	s.slot(launchO1, true)
	o := f.origin(launchO1)
	successor := record.Launch{Node: launchO1.Node, Incarnation: uid(40)}
	last := record.NormalRef{Stream: o.stream, Sequence: o.durable + 1, Creator: successor, Kind: record.NormalLifetimeReportKind, SHA256: record.Hash{1}}
	f.submitBarrier(launchO1, 2)
	s.step()
	s.did("end revoked", f.machine.EndRevokedBarriers(launchO1), nil)
	s.did("seed", nil, f.machine.SeedCoverage([]record.SourceCoverage{{Stream: o.stream, Holder: successor, Through: last.Sequence, Last: last}}))
	f.submitBarrier(launchO2, 3)
	s.step()

	// Another launch replaces A: its Machine starts with what a recovery seeds.
	s.f = newFixture(s.t)
	s.sent, s.barriers, s.dones, s.refs = 0, 0, 0, 0
	f = s.f
	old := f.authority
	old.Sequencer = record.Launch{Node: launchB.Node, Incarnation: uid(41)}
	old.OwnerPartner = launchA
	s.did("seed replaced", nil, f.machine.SeedReplacedA([]record.NormalAuthority{old}, []record.SourceCoverage{{Stream: o.stream, Holder: successor, Through: last.Sequence, Last: last}}))
	f.submit(launchO2, 4, truncate(8))
	s.slot(launchO2, true)
	f.submitBarrier(launchO2, 5)
	s.step()
}

// With runs disabled the Machine is byte for byte the one of the commit before
// "one order for ordinary and phase grants" (r15 slice 4a): events, replies,
// errors, messages and frames equal a transcript that was recorded from it.
func TestWithoutRunsTheMachineIsTheOneBefore(t *testing.T) {
	s := &transcript{t: t}
	s.part("mixed", s.mixed)
	s.part("full stream", s.fullStream)
	s.part("poisoned ledger", s.poisoned)
	s.part("restart", s.restarted)
	got := s.out.String()
	if path := os.Getenv(recordEnv); path != "" {
		if err := os.WriteFile(path, []byte(got), 0o644); err != nil { //nolint:gosec // test data that git tracks
			t.Fatal(err)
		}
		return
	}
	raw, err := os.ReadFile(filepath.Join("testdata", "before_one_order.txt"))
	if err != nil {
		t.Fatal(err)
	}
	want := strings.Split(string(raw), "\n")
	for i, line := range strings.Split(got, "\n") {
		if i >= len(want) || line != want[i] {
			t.Fatalf("line %d differs from the commit before the change:\n%s", i+1, line)
		}
	}
	if len(strings.Split(got, "\n")) != len(want) {
		t.Fatalf("the transcript has %d lines, want %d", len(strings.Split(got, "\n")), len(want))
	}
}
