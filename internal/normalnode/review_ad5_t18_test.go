package normalnode

// The attacks of the review of slice T18 (docs/reviews/REVIEW-ad5-t18.md). A test that names a finding
// holds what the code does today; the cure turns it round.

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"

	"git.buetow.org/homelabfs/internal/coord"
	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/recovery/participant"
	"git.buetow.org/homelabfs/internal/recovery/promise"
	"git.buetow.org/homelabfs/internal/recovery/transition"
)

func (b *besideFiles) chooses(etcd ActivationReader, want record.NormalAuthority) {
	b.t.Helper()
	c, err := b.process().Choose(b.t.Context(), etcd)
	if err != nil || c.Hash != ptHash(b.t, want) {
		b.t.Fatalf("chose %x: %v", c.Hash[:6], err)
	}
}

// inEtcd is besideFiles whose old authority is the one that a coordinator activated.
func inEtcd(t *testing.T) (*besideFiles, *coordinated) {
	t.Helper()
	b := newBeside(t)
	c := newCoordinated(t, b.old.Admitted, b.old.Volumes[0].Volume)
	b.old = c.reserve(50, b.old, record.Hash{1})
	raw, err := record.EncodeNormalAuthority(b.old)
	if err != nil {
		t.Fatal(err)
	}
	b.raw = string(raw)
	writeRaw(t, b.name, b.raw, 0o600)
	b.disk.settle()
	if err := c.activate(50, b.old); err != nil {
		t.Fatal(err)
	}
	return b, c
}

// Finding 1. The first takeover was activated and the node chose its authority. A second one that names the
// first authority again as its predecessor passes D2, the store and I4, and is chosen: what was written under the
// authority between them is in nobody's survey. The disk has that authority, but not that it was activated.
func TestReviewAd5T18ASkippedAuthorityIsNotNoticed(t *testing.T) {
	b, c := inEtcd(t)
	first := c.reserve(51, nextPair(b.old, 2), ptHash(t, b.old))
	b.store(first)
	if err := c.activate(51, first); err != nil {
		t.Fatal(err)
	}
	b.chooses(c.daemon, first)

	fork := c.reserve(52, nextPair(b.old, 2), ptHash(t, b.old)) // of old, not of first
	b.store(fork)
	if err := c.activate(52, fork); err != nil {
		t.Fatal(err)
	}
	b.chooses(c.daemon, fork)
}

// Finding 1, the other half: a predecessor on the disk is not compared with the installed file. Once somebody puts
// the chosen authority in the place of that file, an older one beside it vouches for a fork.
func TestReviewAd5T18AnOlderPredecessorVouches(t *testing.T) {
	b := newBeside(t)
	first, second := nextPair(b.old, 2), nextPair(b.old, 3)
	b.store(first)
	raw, err := record.EncodeNormalAuthority(second)
	if err != nil {
		t.Fatal(err)
	}
	writeRaw(t, b.name, string(raw), 0o600)
	fork := nextPair(b.old, 4)
	if err := b.process().Store(fork, []record.Hash{ptHash(t, first)}); err != nil {
		t.Fatal(err)
	}
	b.chooses(activationOf(t, fork, first), fork)
}

// Finding 2. Sixteen takeovers that all succeeded, and the next one ends at I3, after the old authority was closed.
// Fourteen of the files are of authorities that nobody can name any more.
func TestReviewAd5T18TheBoundStopsAHealthyVolume(t *testing.T) {
	b := newBeside(t)
	at := b.old
	for i := range uint64(maxSuccessorFiles) {
		next := nextPair(b.old, 2+i)
		if err := b.process().Store(next, []record.Hash{ptHash(t, at)}); err != nil {
			t.Fatal(i, err)
		}
		b.chooses(activationOf(t, next, at), next)
		at = next
	}
	next := nextPair(b.old, 100)
	if err := b.process().Store(next, []record.Hash{ptHash(t, at)}); !errors.Is(err, ErrSuccessorRoom) {
		t.Fatal(err)
	}
	// What may go: all but the active one and the ones that its activation names. It then works.
	for i := range uint64(maxSuccessorFiles - 2) {
		if err := os.Remove(b.path(nextPair(b.old, 2+i))); err != nil {
			t.Fatal(err)
		}
	}
	b.chooses(activationOf(t, at, nextPair(b.old, 16)), at)
	if err := b.process().Store(next, []record.Hash{ptHash(t, at)}); err != nil {
		t.Fatal(err)
	}
	b.chooses(activationOf(t, next, at), next)
}

// Finding 3. A damaged or absent predecessor holds the node, and no repeat of an I3 cures it, though that brings
// the right bytes. The way out: the file is moved away and the same bytes are stored again.
func TestReviewAd5T18TheWayOutOfDamage(t *testing.T) {
	b := newBeside(t)
	first, second := nextPair(b.old, 2), nextPair(b.old, 3)
	b.store(first)
	if err := b.process().Store(second, []record.Hash{ptHash(t, first)}); err != nil {
		t.Fatal(err)
	}
	etcd := activationOf(t, second, first)
	writeRaw(t, b.path(first), "torn", 0o600)
	if err := b.process().Store(first, b.preds()); !errors.Is(err, ErrSuccessorFile) {
		t.Fatal("a repeat with the right bytes: ", err)
	}
	if _, err := b.process().Choose(t.Context(), etcd); !errors.Is(err, ErrSuccessorFile) {
		t.Fatal(err)
	}
	if err := os.Rename(b.path(first), filepath.Join(t.TempDir(), "kept")); err != nil {
		t.Fatal(err)
	}
	if _, err := b.process().Choose(t.Context(), etcd); !errors.Is(err, ErrNotSuccessor) {
		t.Fatal("without it: ", err)
	}
	b.store(first)
	b.chooses(etcd, second)
}

// Finding 4. Old's floor was completed and etcd named old; then I4. The choice is old and that floor lets it act:
// a node that had no C1 would install it. A floor that is read after the choice refuses it.
func TestReviewAd5T18TheFloorComesAfterTheChoice(t *testing.T) {
	b, c := inEtcd(t)
	next := c.reserve(51, nextPair(b.old, 2), ptHash(t, b.old))
	b.store(next)
	before := floorOver(t, b.old, c.daemon)
	choice, err := b.process().Choose(t.Context(), c.daemon)
	if err != nil || choice.Successor {
		t.Fatal(err)
	}
	if err := c.activate(51, next); err != nil {
		t.Fatal(err)
	}
	if err := before.Closed(choice.Authority); err != nil {
		t.Fatal("the floor of before: ", err)
	}
	after := floorOver(t, b.old, c.daemon)
	if err := after.Closed(choice.Authority); !errors.Is(err, promise.ErrClosed) {
		t.Fatal("the floor of after: ", err)
	}
	b.chooses(c.daemon, next)
	if err := after.Closed(next); err != nil {
		t.Fatal(err)
	}
}

// movingEtcd answers the first volume from before and the rest from after: I4 between two reads.
type movingEtcd struct {
	before, after *etcdHolds
	reads         int
}

func (e *movingEtcd) GetActivation(ctx context.Context, v fsapi.UUID) (coord.ActivationRecord, error) {
	if e.reads++; e.reads == 1 {
		return e.before.GetActivation(ctx, v)
	}
	return e.after.GetActivation(ctx, v)
}

// I4 between the reads of two volumes: no choice, and the next look has one. So ErrActivationMixed is not for good.
func TestReviewAd5T18AnActivationBetweenTwoReads(t *testing.T) {
	b := newBeside(t)
	v := b.old.Volumes[0]
	v.Volume = id(21)
	b.old.Volumes = append(b.old.Volumes, v)
	raw, err := record.EncodeNormalAuthority(b.old)
	if err != nil {
		t.Fatal(err)
	}
	writeRaw(t, b.name, string(raw), 0o600)
	next := nextPair(b.old, 2)
	b.store(next)
	for what, before := range map[string]*etcdHolds{"old": activationOf(t, b.old), "none": {}} {
		etcd := &movingEtcd{before: before, after: activationOf(t, next, b.old)}
		if _, err := b.process().Choose(t.Context(), etcd); !errors.Is(err, ErrActivationMixed) {
			t.Fatal(what, err)
		}
		b.chooses(etcd, next)
	}
}

// The directory's sync fails behind the rename and the process ends. The next one is told by the system that all is
// synced, though the name is not, and answers I3. After a power cut and I4 the node waits by name. It never takes
// the old authority, and the same bytes from another node end it.
func TestReviewAd5T18ALostNameBehindAFailedSync(t *testing.T) {
	b := newBeside(t)
	next := nextPair(b.old, 2)
	s := b.process()
	syncs := 0
	s.syncDir = func(dir string) error {
		if syncs++; syncs > 1 {
			return errors.New("the disk failed")
		}
		return b.disk.syncDir(dir)
	}
	if err := s.Store(next, b.preds()); !errors.Is(err, ErrSuccessorUnsynced) {
		t.Fatal(err)
	}
	lied := b.process()
	lied.syncDir = func(string) error { return nil }
	if err := lied.Store(next, b.preds()); err != nil {
		t.Fatal(err)
	}
	b.disk.powerCut(false)
	if _, err := b.process().Choose(t.Context(), activationOf(t, next, b.old)); !errors.Is(err, ErrSuccessorAbsent) {
		t.Fatal(err)
	}
	b.store(next)
	b.chooses(activationOf(t, next, b.old), next)
}

// Finding 5, cured in the text: after a failed sync this process stores nothing more, except after that of a new
// file's bytes. That is safe, as the next try writes another file.
func TestReviewAd5T18AFailedSyncOfNewBytesIsNotKept(t *testing.T) {
	b := newBeside(t)
	s := b.process()
	b.disk.noBytes = errors.New("the disk failed")
	if err := s.Store(nextPair(b.old, 2), b.preds()); err == nil || errors.Is(err, ErrSuccessorUnsynced) {
		t.Fatal(err)
	}
	b.disk.noBytes = nil
	if err := s.Store(nextPair(b.old, 2), b.preds()); err != nil {
		t.Fatal(err)
	}
	b.disk.powerCut(false)
	b.chooses(activationOf(t, nextPair(b.old, 2), b.old), nextPair(b.old, 2))
}

// A file system whose rename is a link and an unlink (UFS) can be cut between them. The start refuses the two
// links; I3, which was not answered yet, takes the temporary name away and goes on.
func TestReviewAd5T18ARenameCutInTwo(t *testing.T) {
	b := newBeside(t)
	next := nextPair(b.old, 2)
	b.store(next)
	if err := os.Link(b.path(next), b.name+".successor-tmp-0123456789abcdef"); err != nil {
		t.Fatal(err)
	}
	if _, err := b.process().Choose(t.Context(), activationOf(t, next, b.old)); !errors.Is(err, ErrSuccessorFile) {
		t.Fatal(err)
	}
	b.store(next)
	b.chooses(activationOf(t, next, b.old), next)
}

// Finding 6, cured: a successor that lost a fence of its predecessor is neither stored nor chosen. origintxn relies
// on it that each successor inherits them all (lineage.fencedBefore). One with another fence more is stored, and so is
// one of the same manifest version: no spec says that a takeover raises it.
func TestReviewAd5T18TheFencesAreCompared(t *testing.T) {
	b := newBeside(t)
	next := nextPair(b.old, 2)
	next.ManifestVersion = b.old.ManifestVersion
	next.FenceLineage = []record.Hash{{0xee}}
	if slices.Contains(b.old.FenceLineage, next.FenceLineage[0]) {
		t.Fatal("the same fence")
	}
	if err := b.process().Store(next, b.preds()); !errors.Is(err, ErrNotSuccessor) {
		t.Fatal(err)
	}
	raw, err := record.EncodeNormalAuthority(next)
	if err != nil {
		t.Fatal(err)
	}
	writeRaw(t, b.path(next), string(raw), 0o600) // by other hands
	if _, err := b.process().Choose(t.Context(), activationOf(t, next, b.old)); !errors.Is(err, ErrNotSuccessor) {
		t.Fatal(err)
	}
	next.FenceLineage = append(slices.Clone(b.old.FenceLineage), record.Hash{0xee})
	b.store(next)
	b.chooses(activationOf(t, next, b.old), next)
}

// Finding 7. A node that one authority left out, or that was away at its I3, can store none of the later ones.
func TestReviewAd5T18ANodeThatMissedOne(t *testing.T) {
	b := newBeside(t)
	without, back := nextPair(b.old, 2), nextPair(b.old, 3)
	without.Admitted = []record.UUID{id(3), id(4), id(5)}
	without.Volumes[0].Replicas = without.Admitted
	without.OwnerPartner.Node = id(5)
	if err := b.process().Store(without, b.preds()); !errors.Is(err, ErrNotSuccessor) {
		t.Fatal(err)
	}
	if err := b.process().Store(back, []record.Hash{ptHash(t, without)}); !errors.Is(err, ErrNotSuccessor) {
		t.Fatal(err)
	}
}

// Finding 8, cured: the names are 75 bytes longer than the authority file's. Where they do not fit, there is no
// SuccessorFiles, and I3 need not find out. The longest name that fits works.
func TestReviewAd5T18AFileNameThatIsTooLong(t *testing.T) {
	b := newBeside(t)
	for _, n := range []int{181, 190} {
		if _, err := NewSuccessorFiles(filepath.Join(filepath.Dir(b.name), strings.Repeat("a", n)), id(2)); !errors.Is(err, syscall.ENAMETOOLONG) {
			t.Fatal(n, err)
		}
	}
	deep := "/" + strings.Repeat("directory/", 500) + "authority"
	if _, err := NewSuccessorFiles(deep, id(2)); !errors.Is(err, syscall.ENAMETOOLONG) {
		t.Fatal("a long path: ", err)
	}
	fits := filepath.Join(filepath.Dir(b.name), strings.Repeat("a", 180))
	writeRaw(t, fits, b.raw, 0o600)
	s, err := NewSuccessorFiles(fits, id(2))
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Store(nextPair(b.old, 2), b.preds()); err != nil {
		t.Fatal(err)
	}
}

// secondAttempt asks n for each step as the attempt after the one of heldNode.ask, about the authority of h.
func (h *heldNode) secondAttempt(n *Node, preds ...record.Hash) (errs []error) {
	h.t.Helper()
	for _, step := range everyStep {
		ask := h.ask(n, step)
		ask.Key.Attempt = laterAttempt
		for i := range ask.Closes {
			if ask.Closes[i].Promise != nil {
				ask.Closes[i].Promise = h.promiseOf(laterAttempt, 6, h.auth.RegistryRevision)
			}
		}
		for _, p := range preds {
			c := ask.Closes[0]
			c.Predecessor = p
			ask.Closes = append(ask.Closes, c)
		}
		_, err := askDoor(h.t.Context(), n.takeover.door, ask)
		errs = append(errs, err)
	}
	return errs
}

// Finding 9, the report of the second session. An attempt closes the old authority here, installs its successor
// (I3) and dies before I4. The next attempt has to name the old one, which etcd still names. The node refuses each
// of its steps, and the rights that I3 made admit. If I3 only stores the successor (T18), the node answers.
func TestReviewAd5T18AnAttemptThatDiedBehindI3(t *testing.T) {
	for _, installs := range []bool{true, false} {
		h, n := inRole(t, roleC)
		h.grants.say(nil)
		if ok, err := n.InstallAuthority(); !ok || err != nil {
			t.Fatal(ok, err)
		}
		if err := n.repl.AttachReadiness(NewReadinessGate()); err != nil {
			t.Fatal(err)
		}
		h.closes(n, 0) // C1 and C2 of the first attempt, at epoch 5
		succ := h.auth
		succ.Volumes = slices.Clone(h.auth.Volumes)
		succ.Volumes[0].Epoch = 5
		hash := ptHash(t, succ)
		if installs {
			h.installsUnactivated(n, succ)
		} else {
			files, err := NewSuccessorFiles(h.cfg.Replication.AuthorityFile, n.repl.local.Node)
			if err != nil {
				t.Fatal(err)
			}
			if err := files.Store(succ, []record.Hash{h.hash()}); err != nil {
				t.Fatal(err)
			}
		}
		for i, err := range h.secondAttempt(n) {
			if installs != errors.Is(err, participant.ErrUnknownPredecessor) || !installs && err != nil {
				t.Fatalf("I3 installs %v, step %d: %v", installs, everyStep[i], err)
			}
		}
		admitted := 0
		for _, r := range n.repl.roles.rights[hash] {
			if leave, err := r.Admit(); err == nil {
				admitted++
				leave()
			}
		}
		if (admitted > 0) != installs {
			t.Fatalf("I3 installs %v: %d rights under the successor admit", installs, admitted)
		}
	}
}

func (h *heldNode) installsUnactivated(n *Node, succ record.NormalAuthority) {
	h.t.Helper()
	p, err := NewTransitionParticipant(n.repl, TransitionParticipantConfig{})
	if err != nil {
		h.t.Fatal(err)
	}
	inst := ptInstallation(id(90), succ, h.auth)
	inst.Expected[2] = n.repl.local
	if _, err := p.Send(h.t.Context(), i3(id(90), n.repl.local.Node), n.repl.local, transition.InstallRequest{Installation: &inst}); err != nil {
		h.t.Fatal(err)
	}
}

// Neither of the other names helps: both authorities in one ask are over one volume, and the successor alone is
// known only where I3 came. What ends it is a restart of the node, which then has the old one from its disk; but
// that is another launch, and the one before is to be closed by a proof.
func TestReviewAd5T18NoOtherNameHelps(t *testing.T) {
	h, n := inRole(t, roleC)
	h.grants.say(nil)
	if ok, err := n.InstallAuthority(); !ok || err != nil {
		t.Fatal(ok, err)
	}
	h.closes(n, 0)
	succ := h.auth
	succ.Volumes = slices.Clone(h.auth.Volumes)
	succ.Volumes[0].Epoch = 5
	old := h.auth
	h.change(func(a *record.NormalAuthority) { *a = succ }) // the next attempt names the successor, and this node has no I3
	for i, err := range h.secondAttempt(n) {
		if !errors.Is(err, participant.ErrUnknownPredecessor) {
			t.Fatalf("the successor without I3, step %d: %v", everyStep[i], err)
		}
	}
	h.change(func(a *record.NormalAuthority) { *a = old })
	for i, err := range h.secondAttempt(n, ptHash(t, succ)) {
		if err == nil {
			t.Fatalf("both, step %d", everyStep[i])
		}
	}
	if err := n.repl.AttachReadiness(NewReadinessGate()); err != nil {
		t.Fatal(err)
	}
	h.installsUnactivated(n, succ)
	for i, err := range h.secondAttempt(n, ptHash(t, succ)) {
		if err == nil {
			t.Fatalf("both behind I3, step %d", everyStep[i])
		}
	}
	if err := n.Close(); err != nil {
		t.Fatal(err)
	}
	again := h.start()
	if again.repl.Installed() {
		t.Fatal("installed over a kept promise")
	}
	if ok, err := again.InstallAuthority(); ok || !errors.Is(err, promise.ErrClosed) {
		t.Fatal(ok, err)
	}
	for i, err := range h.secondAttempt(again) {
		if err != nil {
			t.Fatalf("after a restart, step %d: %v", everyStep[i], err)
		}
	}
}
