//go:build linux

package daemoncli

// A whole second takeover with the commands of an operator alone (task ad5, T14).

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/normalnode"
	"git.buetow.org/homelabfs/internal/recovery/etcdgate"
	"git.buetow.org/homelabfs/internal/replication/receiver"
)

// comesBack loses A, lets C take over with B, and starts the guest of A again. It gives the authority of C and what takeover-base wrote.
func (l *wholeLab) comesBack() (second record.Hash, copied []string) {
	l.t.Helper()
	return l.comesBackBeside(0)
}

// comesBackBeside is comesBack where node away is down too, if it is not A.
func (l *wholeLab) comesBackBeside(away int) (second record.Hash, copied []string) {
	l.t.Helper()
	p := l.p
	l.stopOne(0)
	attempt := l.begins(2)
	if away == 0 {
		l.approves(l.waitsForAPerson(), attempt)
	} else {
		l.approvesEach(attempt)
	}
	if c := l.isOver(); c.State != "FINISHED" {
		l.t.Fatalf("%+v", c)
	}
	p.ends()
	p.await("the first write", func() bool { return l.serves[1].node.Replication().FirstWriteWait() == nil })
	p.await("the gate of C to open", func() bool { return l.serves[2].etcdGate.keeper.Status().State == etcdgate.Open })
	p.firstRead(2)
	p.must(2, createCommand(p.root(2), "of the second authority"))
	r, _, err := l.give(2, "takeover-base", "--volume", l.configs[2].VolumeID)
	if err != nil || len(r.Files) != 2 {
		l.t.Fatalf("%+v, %v", r, err)
	}
	l.mu.Lock()
	l.rig.Boot(l.node(0), 9, true)
	l.mu.Unlock()
	l.boots(0, l.configs[0].AllOriginTakeoverGuestLaunch)
	_, second, _ = l.serves[2].node.Replication().InstalledAuthority()
	return second, r.Files
}

// brings is the person who copies one of these files to A.
func (l *wholeLab) brings(name string) {
	l.t.Helper()
	raw, err := os.ReadFile(name)
	to := filepath.Join(filepath.Dir(l.configs[0].AllOriginAuthority), filepath.Base(name))
	if err = errors.Join(err, os.WriteFile(to, raw, 0o600)); err != nil {
		l.t.Fatal(err)
	}
}

func (l *wholeLab) follows(hash record.Hash) bool {
	_, has, ok := l.serves[0].node.Replication().InstalledAuthority()
	return ok && has == hash
}

// A is lost and C takes over with B. The guest of A starts again, a person copies what takeover-base wrote, and the daemon of A
// follows by itself. Then B is lost: takeover-start at A ends with C as the sequencer, and A takes the writes of clients.
func TestOneCommandRunsASecondTakeover(t *testing.T) {
	l := newWholeLab(t)
	if _, _, err := l.give(2, "takeover-base", "--volume", l.configs[2].VolumeID); err == nil || !strings.Contains(err.Error(), normalnode.ErrNoBase.Error()) {
		t.Fatalf("the base of a first authority: %v", err)
	}
	p := l.p
	second, copied := l.comesBack()
	for _, name := range copied {
		l.brings(name)
	}
	p.startsOnCopy(0)
	p.await("A under the successor", func() bool { return l.follows(second) })
	p.must(2, createCommand(p.root(2), "with A back"))
	for _, m := range []int{1, 2} {
		p.await("the copy of daemon "+itoa(m)+" at A", func() bool { return p.behind(m, 0) == 0 })
	}

	l.mu.Lock()
	l.at, l.lost = 0, l.node(1)
	l.mu.Unlock()
	named := []string{"--volume", l.configs[0].VolumeID, "--lost-node", l.configs[1].NodeID, "--authority", hexHash(second)}
	for _, m := range []int{0, 2} {
		if got := planNamesOf(l.plan(m, named...).Blocks); len(got) != 0 {
			t.Errorf("the plan of daemon %d has %v", m, got)
		}
	}
	l.stopOne(1)
	r, _, err := l.give(0, "takeover-start", named...)
	if err != nil || r.Attempt == "" {
		t.Fatalf("%+v, %v", r, err)
	}
	l.approves(l.waitsForAPerson(), r.Attempt)
	if c := l.isOver(); c.State != "FINISHED" {
		t.Fatalf("%+v", c)
	}
	l.nowStops(1, 1, 0)
	p.await("the gate of A", func() bool { return l.serves[0].etcdGate.keeper.Status().State == etcdgate.Open })
	p.await("a write at A", func() bool {
		_, err := p.call(0, clientRoot, createCommand(p.root(0), "of the third authority"))
		return err == nil || errors.Is(err, fsapi.Exists)
	})
	for _, name := range []string{"of1", "of2", "of the second authority", "with A back"} {
		if _, err := p.call(0, clientRoot, fsapi.Command{Operation: fsapi.Lookup, Parent: p.root(0), Name: name, Unreferenced: true}); err != nil {
			t.Errorf("%s at A: %v", name, err)
		}
	}
	if _, err := os.Stat(filepath.Join(l.configs[0].ControlDir, "normal-journal", receiver.LostRoot)); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("A says that its disk lost frames: %v", err)
	}
}
