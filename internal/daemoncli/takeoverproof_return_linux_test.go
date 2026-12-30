//go:build linux

package daemoncli

// Node A comes back behind a takeover (task ad5, T14).

import (
	"bytes"
	"encoding/hex"
	"errors"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"testing"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/normalnode"
	"git.buetow.org/homelabfs/internal/recovery/survey"
	"git.buetow.org/homelabfs/internal/replication/receiver"
)

// A was lost, and B and C serve without it. A starts again with its disk: it keeps copies of all that both write, and takes no call.
func TestProofAComesBack(t *testing.T) {
	p := newServeProof(t)
	x := p.toI4()
	x.serves(2)
	x.serves(1)
	x.awaitsPair()
	x.goesOn()

	x.comesBack("behind")
	if err := p.serves[0].node.Client().Dispatch(t.Context(), fsapi.NewRequest(clientRoot), createCommand(p.root(2), "at old A")); !errors.Is(err, normalnode.ErrKeepsCopies) {
		t.Errorf("a client at A: %v", err)
	}
	p.stopOne(0)
	p.must(2, createCommand(p.root(2), "while A is away again"))
	x.comesBack("behind the second return") // with a launch that B and C, which run on, never saw
	p.stopOne(0)
	for _, m := range []int{1, 2} {
		x.copied(m)
	}
}

// comesBack starts A, and wants its copies whole once C wrote name.
func (x *activated) comesBack(name string) {
	x.t.Helper()
	p := x.p
	p.startsOnCopy(0)
	x.bringsSuccessor(0)
	node := p.serves[0].node
	p.await("A under the successor", func() bool {
		ok, err := node.FollowSuccessor(x.t.Context(), p.serves[0].reopening)
		if err != nil {
			x.t.Log(err)
		}
		return ok
	})
	if _, hash, _ := node.Replication().InstalledAuthority(); hash != x.asks[2].Hash {
		x.t.Fatalf("A is under %x", hash)
	}
	p.must(2, createCommand(p.root(2), name))
	for _, m := range []int{1, 2} {
		p.await("the copy of daemon "+itoa(m)+" at A", func() bool { return p.behind(m, 0) == 0 })
	}
	if _, err := os.Stat(filepath.Join(p.configs[0].ControlDir, "normal-journal", receiver.LostRoot)); !errors.Is(err, fs.ErrNotExist) {
		x.t.Errorf("A says that its disk lost frames: %v", err)
	}
}

// startsOnCopy starts daemon m on a copy of its disk: in this process its view, which published, keeps the first one for good.
func (p *proof) startsOnCopy(m int) {
	p.t.Helper()
	p.ontoCopy(m)
	p.starts(m)
}

// ontoCopy gives daemon m, which does not run, a copy of its disk.
func (p *proof) ontoCopy(m int) {
	p.t.Helper()
	c := p.configs[m]
	dir := filepath.Join(p.t.TempDir(), "control")
	if out, err := exec.CommandContext(p.t.Context(), "cp", "-a", c.ControlDir, dir).CombinedOutput(); err != nil {
		p.t.Fatalf("%v: %s", err, out)
	}
	if err := os.Remove(filepath.Join(dir, serveAdminSocket)); err != nil && !errors.Is(err, fs.ErrNotExist) {
		p.t.Fatal(err)
	}
	c.ControlDir, c.AllOriginAuthority = dir, filepath.Join(dir, "authority")
	p.configs[m] = c
	writeAllOrigin(p.t, filepath.Join(filepath.Dir(dir), "config.json"), c)
}

// bringsSuccessor puts the file of the successor and its base beside the authority file of daemon m, as a person can.
func (x *activated) bringsSuccessor(m int) {
	x.t.Helper()
	name := ".successor-" + hex.EncodeToString(x.asks[2].Hash[:])
	raw, err := os.ReadFile(x.p.configs[2].AllOriginAuthority + name)
	if err == nil {
		err = os.WriteFile(x.p.configs[m].AllOriginAuthority+name, raw, 0o600)
	}
	if err != nil {
		x.t.Fatal(err)
	}
	var bases [2]bytes.Buffer
	for i := range bases {
		if err := x.p.serves[i+1].node.WriteBase(x.t.Context(), &bases[i]); err != nil {
			x.t.Fatal(err)
		}
	}
	if !bytes.Equal(bases[0].Bytes(), bases[1].Bytes()) {
		x.t.Error("B and C have another base")
	}
	if err := os.WriteFile(x.p.configs[m].AllOriginAuthority+".base-"+hex.EncodeToString(x.asks[2].Hash[:]), bases[0].Bytes(), 0o600); err != nil {
		x.t.Fatal(err)
	}
}

// copied wants at A what daemon m has in its journal of the second authority.
func (x *activated) copied(m int) {
	x.t.Helper()
	i := slices.IndexFunc(x.p.journalsOf(m), func(j survey.Journal) bool { return j.Stream.Epoch == x.asks[2].Authority.Volumes[0].Epoch })
	if i < 0 {
		x.t.Fatalf("daemon %d has no journal of the second authority", m)
	}
	j := x.p.journalsOf(m)[i]
	copied := x.p.framesOf(0, j.Stream)
	if len(copied) < 20 || !slices.EqualFunc(copied, j.Frames[:len(copied)], bytes.Equal) {
		x.t.Errorf("A has %d of the %d frames of daemon %d, or other ones", len(copied), len(j.Frames), m)
	}
	x.t.Logf("A has %d of the %d frames of daemon %d", len(copied), len(j.Frames), m)
}

// behind is by how much the copies of daemon to lack what daemon m has for it. It is large as long as nothing is known of one.
func (p *proof) behind(m, to int) (frames uint64) {
	p.t.Helper()
	r, err := p.lagOf(m)
	if err != nil || r.ReplicationLag == nil {
		p.t.Logf("daemon %d: %+v, %v", m, r, err)
		return 1 << 32
	}
	known := false
	for _, e := range r.ReplicationLag.Entries {
		if e.ReplicaNode == p.configs[to].NodeID && e.StreamOrigin == p.configs[m].NodeID {
			known, frames = true, frames+e.FramesBehind
		}
	}
	if !known || r.ReplicationLag.LastPassCut {
		return 1 << 32
	}
	return frames
}
