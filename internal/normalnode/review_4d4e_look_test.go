package normalnode

import (
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/origintxn"
	"git.buetow.org/homelabfs/internal/replication/sequencer"
	"git.buetow.org/homelabfs/internal/sim"
	"git.buetow.org/homelabfs/internal/vfs"
)

// Review of r15 slice 4d-4e (0a40b815), my own attacks. Report: Part 2 of
// REVIEW-r15-4d4d-look.md.

// lookRead is runWorld.read without a Fatal, for a goroutine that is not the test's.
func (r *runWorld) lookRead(session string, atLeast *record.SelectedRef) (record.ReadReply, error) {
	a := r.nodes[roleA].r
	a.mu.Lock()
	reads, hash := a.reads, a.hash
	a.mu.Unlock()
	if reads == nil {
		return record.ReadReply{}, ErrNotReady
	}
	v := r.authority.Volumes[0].Volume
	q := record.ReadRequest{Kind: 3, Read: sim.UUID(r.seed, "read/"+session), Volume: v, View: r.view, Object: record.ObjectID{Home: v, Allocation: sim.UUID(1, "root")}, AtLeast: atLeast}
	out, err := reads.Serve(r.t.Context(), record.NormalControl{Header: record.ControlHeader{Authority: hash, Closure: r.authority.Closure,
		Sender: r.nodes[roleC].launch, Receiver: r.nodes[roleA].launch, Session: sim.UUID(r.seed, session)}, Payload: q})
	if err != nil {
		return record.ReadReply{}, err
	}
	return out.Payload.(record.ReadReply), nil
}

type lookReply struct {
	reply record.ReadReply
	err   error
}

var errLookManifest = errors.New("wrong manifest between the note and the view")

type lookManifest struct {
	coverage Coverage
	err      error
}

// lookCoverage is what A says in the manifest of a session that opens now.
func (r *runWorld) lookCoverage() (m lookManifest) {
	hash, err := record.NormalAuthorityHash(r.authority)
	if err != nil {
		return lookManifest{err: err}
	}
	m.coverage, m.err = r.nodes[roleA].r.roles.coverage(hash, true)
	return m
}

// transactionPlanner.show: the cut is noted, then the view is asked, then the cut is taken
// back if the view refuses. The read server takes no stream lock, so a reader can name the
// cut in the time between; it cannot have it from a reply, but the certificate is in A's
// journal and with B. Such a read must never be answered with the effect before the view
// shows it. If the view refuses, the read is not answered at all, and afterwards the same
// reader and another one are refused too: nobody is told a cut that was taken back.
//
// A's manifest for a session that opens in that time does not wait for the view (Store.Shown).
// It names the cut as selected and not as visible: a replica takes that as published, and
// the view may still refuse.
func TestLook4d4eAReaderNamesTheCutBetweenTheNoteAndTheView(t *testing.T) {
	for _, refused := range []bool{false, true} {
		t.Run(map[bool]string{false: "the view shows it", true: "the view refuses"}[refused], func(t *testing.T) {
			d := &markedDomain{}
			r := newMarkedWorld(t, 110, d)
			cl := r.closure()
			between := make(chan lookReply, 1)
			var early *lookReply
			manifest := make(chan lookManifest, 1)
			var manifested atomic.Bool
			d.notes(func() *PublishedLog { return cl.published }, func() error {
				cut, ok := cl.published.Newest()
				if !ok {
					return errors.New("nothing is noted")
				}
				// The view holds its lock here and waits, perhaps for a domain that needs this
				// manifest for a new session. So it must come before this step ends.
				go func() { manifest <- r.lookCoverage() }()
				select {
				case m := <-manifest:
					if v := m.coverage.Visible; m.err != nil || m.coverage.Selected == nil || *m.coverage.Selected != cut || v != nil && v.Slot.Serial >= cut.Slot.Serial {
						return fmt.Errorf("the manifest made in between names %+v as selected and %+v as visible: %w", m.coverage.Selected, v, errors.Join(m.err, errLookManifest))
					}
					manifested.Store(true)
				case <-time.After(gcWait):
					return fmt.Errorf("the manifest waits for the view: %w", errLookManifest)
				}
				go func() {
					reply, err := r.lookRead("early", &cut)
					between <- lookReply{reply, err}
				}()
				select {
				case x := <-between:
					early = &x
				case <-time.After(200 * time.Millisecond): // it waits for the view
				}
				if refused {
					return errors.New("the domain does not stand by its word")
				}
				return nil
			})
			out := answered(r, r.rename(1, "one", "two"))
			noted := d.noted.Load()
			if noted == nil {
				t.Fatal("no cut was noted")
			}
			if early == nil {
				select {
				case x := <-between:
					early = &x
					t.Log("the read that named the noted cut waited for the view's step")
				case <-time.After(gcWait):
					t.Fatal("the read that named the noted cut never ends")
				}
			} else {
				t.Logf("the read that named the noted cut was answered at once: %v", early.err)
			}
			if early.err == nil && (refused || out.State != fsapi.Committed || early.reply.Cut != *noted || listed(early.reply) != "two") {
				t.Fatalf("the read between the note and the view was answered: cut %+v, names %q; the client heard state %v", early.reply.Cut, listed(early.reply), out.State)
			}
			if early.err != nil && errors.Is(early.err, fsapi.Invalid) {
				t.Fatalf("a cut that is noted is called invalid: %v", early.err)
			}
			if !manifested.Load() {
				t.Fatalf("no right manifest was made between the note and the view; the client heard %+v", out)
			}
			if m := r.lookCoverage(); m.err != nil || refused && (m.coverage.Visible != nil || m.coverage.Selected != nil) || !refused && (m.coverage.Visible == nil || *m.coverage.Visible != *noted) {
				t.Fatalf("refused %v, a manifest after the step: %+v, %v", refused, m.coverage, m.err)
			}
			for _, session := range []string{"early", "other"} {
				for _, name := range []*record.SelectedRef{nil, noted} {
					reply, err := r.lookRead(session, name)
					switch {
					case refused && err == nil:
						t.Fatalf("after the view refused, reader %q is answered at %+v with %q", session, reply.Cut, listed(reply))
					case refused && name != nil && !errors.Is(err, fsapi.Invalid):
						t.Fatalf("reader %q names the cut that was taken back: %v", session, err)
					case !refused && (err != nil || reply.Cut != *noted || listed(reply) != "two"):
						t.Fatalf("after the view showed the cut, reader %q gets %+v, %q, %v", session, reply.Cut, listed(reply), err)
					}
				}
			}
			if refused {
				if _, ok := cl.published.Newest(); ok || cl.published.wrote() {
					t.Fatal("the cut is still in the log")
				}
				if errors.Is(early.err, sequencer.ErrNoPublishedCut) {
					t.Fatalf("the gate of the view was open: %v", early.err)
				}
			}
		})
	}
}

// lookNext is the authority after a, with the same launches.
func lookNext(a record.NormalAuthority) record.NormalAuthority {
	next := a
	next.RegistryRevision++
	next.ManifestVersion++
	next.Volumes = slices.Clone(a.Volumes)
	next.Volumes[0].Epoch++
	return next
}

// errGone no longer stands behind a view that showed transactions alone. So this is what
// else stands there. A process commits only transactions, and its roles are released. Then
// each way to an authority without a true recovery is tried in that same process: the same
// authority again, the same with a new revision, the next epoch without evidence, with an
// evidence that names nothing, with roles that take no evidence, another volume, and this
// node as B and as a third node of the next authority. None may give A a view, and after all
// of them the true recovery still has every answer.
func TestLook4d4eAfterTransactionsAloneNoInstallBeginsEmpty(t *testing.T) {
	w := newPowerWorld(t, 111, vfs.Lose)
	if !w.begin() || !w.work(2) {
		t.Fatal("dark")
	}
	a := w.nodes[roleA].r
	cl := w.closure()
	if _, ok := cl.published.Newest(); !ok || cl.published.wrote() {
		t.Fatal("the log has no cut of a transaction, or an ordinary one")
	}
	first := w.authority
	revision := first
	revision.RegistryRevision++
	volume := lookNext(first)
	volume.Volumes[0].Volume = sim.UUID(111, "another volume")
	asB := lookNext(first)
	asB.Sequencer, asB.OwnerPartner = w.nodes[roleB].launch, w.nodes[roleA].launch
	asC := lookNext(first)
	asC.Sequencer, asC.OwnerPartner = w.nodes[roleB].launch, w.nodes[roleC].launch
	nothing := func(e *runEvidence) { *e = runEvidence{} }
	evidence := a.roles.cfg.runs.evidence
	for i, x := range []struct {
		name      string
		authority record.NormalAuthority
		hide      func(*runEvidence)
		noHandIn  bool
	}{
		{"the next epoch, and nobody proves anything", lookNext(first), nothing, false},
		{"the same authority again", first, nil, false},
		{"the same authority with a new revision", revision, nothing, false},
		{"the next epoch, and the roles take no evidence", lookNext(first), nil, true},
		{"the next epoch, with an evidence that names no disk", lookNext(first), func(e *runEvidence) { e.Disks, e.Copies = nil, nil }, false},
		{"another volume", volume, nothing, false},
		{"this node as B of the next one", asB, nothing, false},
		{"this node as the third of the next one", asC, nothing, false},
	} {
		w.hide = x.hide
		if x.noHandIn {
			a.roles.cfg.runs.evidence = nil
		}
		w.lineage = append(w.lineage, x.authority)
		err := a.Install(x.authority)
		w.lineage = w.lineage[:len(w.lineage)-1]
		w.hide, a.roles.cfg.runs.evidence = nil, evidence
		if err == nil {
			hash, herr := record.NormalAuthorityHash(x.authority)
			if herr != nil {
				t.Fatal(herr)
			}
			if c, cerr := a.roles.closureFor(hash); cerr == nil && c != nil {
				t.Fatalf("%d, %s: A has a view again, without a recovery", i, x.name)
			}
			t.Fatalf("%d, %s: installed over what the transactions wrote", i, x.name)
		}
		if !errors.Is(a.Ready(), ErrNotReady) {
			t.Fatalf("%d, %s: refused with %v, and the node is ready", i, x.name, err)
		}
		if errors.Is(err, errGone) {
			t.Fatalf("%d, %s: errGone: %v", i, x.name, err)
		}
		t.Logf("%s: %s", x.name, lookWhy(err))
	}
	w.cut(false)
	w.finish()
}

// lookWhy is the beginning of a refusal.
func lookWhy(err error) string {
	s := strings.ReplaceAll(err.Error(), "\n", " | ")
	if len(s) > 260 {
		s = s[:260] + "..."
	}
	return s
}

// A second view in the same process, after one that showed transactions alone. True
// evidence cannot bring it there, since this launch must have ended for it; so the control
// plane calls it ended here, as in E2. Then errGone is all that stood between, and it is
// gone: the second view must begin from what the disks prove, with every answer and every
// rename, and never empty.
func TestLook4d4eASecondViewInTheSameProcessBeginsFromTheDisks(t *testing.T) {
	w := newPowerWorld(t, 112, vfs.Lose)
	if !w.begin() || !w.work(2) {
		t.Fatal("dark")
	}
	a := w.nodes[roleA].r
	hash, err := record.NormalAuthorityHash(w.authority)
	if err != nil {
		t.Fatal(err)
	}
	frames, err := w.nodes[roleB].r.roles.partners.Seal(hash)
	if err != nil {
		t.Fatal(err)
	}
	old := w.nodes[roleA].launch
	w.sealed = append(w.sealed, origintxn.Equivalent{Authority: hash, Holder: w.nodes[roleB].launch, Missing: old.Node, Frames: frames})
	w.hide = func(e *runEvidence) { e.Ended = append(e.Ended, old) }
	w.authority = lookNext(w.authority)
	w.lineage = append(w.lineage, w.authority)
	err = a.Install(w.authority)
	w.lineage = w.lineage[:len(w.lineage)-1]
	if err != nil {
		t.Logf("the second view is refused: %s", lookWhy(err))
		if errors.Is(err, errGone) {
			t.Fatal("errGone")
		}
		return
	}
	if got := w.names(); got != script[1][1] {
		t.Fatalf("the second view of this process shows %q, and the clients were told of %q", got, script[1][1])
	}
	if base := a.roles.begins.base; base == 0 || a.roles.begins.history == nil {
		t.Fatalf("the second view begins without a history, behind %d", base)
	}
	t.Logf("the second view shows %q and goes on behind %d", w.names(), a.roles.begins.base)
}

// WAITING(restart), and its text followed. The view refuses the cut of a transaction whose
// COMPLETE is protected, so the service fails with the view reserved. An install then says
// WAITING(restart) and that the COMMIT is decided. The text says: start the node again, and
// a new authority recovers the transaction. So A is started again, and the transaction must
// then be COMMITTED, once.
func TestLook4d4eTheTextOfWaitingRestartIsFollowed(t *testing.T) {
	d := &markedDomain{}
	w := newMarkedPowerWorld(t, 113, d)
	if !w.begin() || !w.work(0) {
		t.Fatal("dark")
	}
	d.notes(func() *PublishedLog { return w.closure().published }, func() error { return errors.New("the domain does not stand by its word") })
	c := w.rename(1, script[0][0], script[0][1])
	w.asked = append(w.asked, asked{1, 0})
	out, ok := ask(w, c)
	if !ok || out.State != fsapi.Indeterminate {
		t.Fatalf("the client of the refused cut: %+v, %v", out, ok)
	}
	a := w.nodes[roleA].r
	w.hide = func(e *runEvidence) { *e = runEvidence{} }
	err := a.Install(lookNext(w.authority))
	w.hide = nil
	status := a.RestartWait()
	if err == nil || status == nil || !errors.Is(err, errHeld) {
		t.Fatalf("the install: %v; the status: %v", err, status)
	}
	for _, word := range []string{"WAITING(restart)", "its COMMIT is decided", "Start the node again"} {
		if !strings.Contains(status.Error(), word) || !strings.Contains(err.Error(), "WAITING(restart)") {
			t.Fatalf("the status lacks %q, or the install does not say it: %v; %v", word, status, err)
		}
	}
	if err := a.Install(w.authority); err == nil || !errors.Is(a.Ready(), ErrNotReady) {
		t.Fatalf("the old authority again in this process: %v", err)
	}
	w.cut(false) // the text: start the node again
	w.finish()
	if got := w.told[1]; got.State != fsapi.Committed || w.aborts != 0 {
		t.Fatalf("after the restart the decided transaction is %+v, %d aborted", got, w.aborts)
	}
}

// A text that cost the recovery if it was followed in its second half. A's journal ends in a
// frame that was cut off, and B lives with its copy. The refusal said of B's launch: "seal
// it, or prove that it ended". Since O2 it says "seal it, do not stop it", and why, and the
// refusal behind an ended B does not ask for what B sealed any more; the test asks for both. Sealing gives the copy, and the recovery goes on. Ending B
// (a restart is the way to prove it) loses the only copy: then the cut end is refused for
// good. Nothing is lost silently, but the volume stays refused. This shows both ways.
func TestLook4d4eEndingBInsteadOfSealingIt(t *testing.T) {
	w := newPowerWorld(t, 114, vfs.Lose)
	if !w.begin() || !w.work(1) {
		t.Fatal("dark")
	}
	w.cut(false)
	w.lookCutEnd(100)
	sealed, ended := w.sealed, len(w.ended)
	b := w.lineage[len(w.lineage)-1].OwnerPartner
	install := func() error {
		w.lineage = append(w.lineage, w.authority)
		defer func() { w.lineage = w.lineage[:len(w.lineage)-1] }()
		return w.nodes[roleA].r.Install(w.authority)
	}
	w.sealed = nil // nobody sealed B yet
	err := install()
	if err == nil || !strings.Contains(err.Error(), "seal it, do not stop it") || !strings.Contains(err.Error(), "can lose the only copy") || strings.Contains(err.Error(), "prove that it ended") {
		t.Fatalf("B lives and is not sealed: %v", err)
	}
	t.Logf("B lives: %s", lookEnd(err))
	w.ended = append(w.ended, b) // the operator ended B, and says so
	err = install()
	if err == nil || !strings.Contains(err.Error(), "was cut off") {
		t.Fatalf("B ended, and its copy with it: %v", err)
	}
	t.Logf("B ended: %s", lookEnd(err))
	if strings.Contains(err.Error(), "B sealed of its RAM") || !strings.Contains(err.Error(), "nobody can hand that in any more") || !strings.Contains(err.Error(), "the volume stays refused") {
		t.Fatalf("the refusal behind an ended B asks for what no longer exists, or does not say what that means: %s", lookEnd(err))
	}
	w.ended, w.sealed = w.ended[:ended], sealed // the other way: B was sealed
	w.finish()
}

// lookEnd is the end of a refusal, where it says what to do.
func lookEnd(err error) string {
	s := strings.ReplaceAll(err.Error(), "\n", " | ")
	if len(s) > 900 {
		s = "..." + s[len(s)-900:]
	}
	return s
}
