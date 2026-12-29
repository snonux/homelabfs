//go:build linux

package daemoncli

import (
	"bytes"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"git.buetow.org/homelabfs/internal/admin"
	"git.buetow.org/homelabfs/internal/coord"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/normalnode"
	"git.buetow.org/homelabfs/internal/recovery/participant"
	"git.buetow.org/homelabfs/internal/recovery/tornwitness"
)

const (
	before6a  = "4109aad2e^" // knows the key and the promise floor, but no stored answer
	before6j  = "777a4bba0"  // knows stored answers, and reads no ask
	olderTree = "../.."
)

// olderBuild makes the command as it was at a commit of this repository. Without its history there is none.
func olderBuild(t *testing.T, commit string) string {
	t.Helper()
	if err := exec.CommandContext(t.Context(), "git", "-C", olderTree, "cat-file", "-e", commit+"^{commit}").Run(); err != nil {
		t.Skipf("no history here with %s: %v", commit, err)
	}
	dir := t.TempDir()
	tree, tar := filepath.Join(dir, "tree"), filepath.Join(dir, "tree.tar")
	program := filepath.Join(dir, "homelabfs")
	for _, step := range [][]string{
		{"git", "-C", olderTree, "archive", "-o", tar, commit}, {"mkdir", tree}, {"tar", "-xf", tar, "-C", tree},
		{"go", "-C", tree, "build", "-o", program, "./cmd/homelabfs"},
	} {
		if out, err := exec.CommandContext(t.Context(), step[0], step[1:]...).CombinedOutput(); err != nil {
			t.Fatalf("%v: %v\n%s", step, err, out)
		}
	}
	return program
}

// C33, an older build. A node answered D3, and an older command is started over its disk. One of before 6j holds
// it as this one does. One of before 6a knows nothing of the answer. It holds the node all the same, for the birth
// record of this build (birth-v1, docs/spec/Checkpoints-W3-noted-disks.md) is data to it that it does not know. A
// disk without that record it would take: so C89, the order of the upgrade, still counts. A promise (C1) holds with
// each. After each this build finds its answers as they were.
func TestAnOlderBuildOnTheSameDisk(t *testing.T) {
	for commit, held := range map[string]string{before6a: normalnode.HeldEarlierData, before6j: normalnode.HeldGates} {
		t.Run(commit, func(t *testing.T) {
			t.Parallel()
			older := olderBuild(t, commit)
			if commit == before6j {
				t.Run("as C of a volume", func(t *testing.T) { olderPeer(t, older) })
			}
			e, s := startEtcdMembers(t, 1), newServeCluster(t)
			takeoverKeys(t, e.pki, e.endpoints...)(&s.configs[0])
			writeAllOrigin(t, configName(s.configs[0]), s.configs[0])
			revision := livePolicy(t, e.client(coord.Operator), s)
			daemon, c := up(t, s, 0), newController(t, s, 1)
			session, launch := c.session(0)
			c.authorize(launch)
			c.reserve(e, revision, 60)
			gate := c.request(participant.StepGate, launch)
			answer := c.answered(session, gate)
			daemon.ends(t)
			c.olderHolds(older, held)

			daemon = up(t, s, 0)
			session, second := c.session(0)
			if again, _ := c.says(session, gate); !bytes.Equal(again, answer) {
				t.Fatal("the answer is another one")
			}
			c.stopped(0)
			promised := c.answered(session, c.request(participant.StepPromise, second))
			daemon.ends(t)
			c.olderHolds(older, normalnode.HeldClosed)

			daemon = up(t, s, 0)
			session, _ = c.session(0)
			if again, _ := c.says(session, c.request(participant.StepPromise, second)); !bytes.Equal(again, promised) {
				t.Fatal("the answer is another one")
			}
			daemon.ends(t)
		})
	}
}

// olderHolds starts the command older over the disk of daemon 0, and ends it once it holds the node for the reason.
func (c *controller) olderHolds(older, reason string) {
	c.t.Helper()
	config := c.s.configs[0]
	daemon := run(c.t, config, exec.CommandContext(c.t.Context(), older, "replication-serve", "--config", configName(config)))
	eventually(c.t, "the older build", func() error {
		r, err := admin.Call(c.t.Context(), filepath.Join(config.ControlDir, serveAdminSocket), admin.Request{Version: 1, Operation: "replication-lag"})
		if err != nil {
			return err
		}
		switch h := r.ReplicationLag.NotInstalled; {
		case h == nil:
			c.t.Fatal("it serves")
			return nil
		case h.Reason == reason:
			return nil
		default:
			return fmt.Errorf("%+v", h)
		}
	})
	daemon.ends(c.t)
}

// olderPeer has the older command as C of a volume that serves, beside A and B with the key (T6 step 8). The key is
// off at C: with it, C would wait for the word SERVING, which this test cannot give to another process. The volume takes
// as many writes of B as its view holds; the rest is NO_SPACE, for with this C no checkpoint is complete and nothing is
// released. C offers no takeover session. The asker at B gets every answer of B, and the silence of C is no answer.
func olderPeer(t *testing.T, older string) {
	p := newProof(t, startEtcdMembers(t, 1), "", func(s *catchUpCluster) {
		s.set(2, func(c *Config) { c.AllOriginTakeover, c.AllOriginReadiness = false, false }) // nobody can tell it SERVING
	})
	t.Cleanup(p.serveCluster.stop)
	c := p.configs[2]
	// the harness gave it a birth record; the older command makes none, and takes no disk that has one
	if err := os.RemoveAll(filepath.Join(cl5Root(p.catchUpCluster, 2), tornwitness.BirthTree)); err != nil {
		t.Fatal(err)
	}
	daemon := run(t, c, exec.CommandContext(t.Context(), older, "replication-serve", "--config", configName(c)))
	p.starts(0)
	p.starts(1)
	p.lives[2] = []record.Launch{{Node: nodeOf(t, c), Incarnation: uuidN(42)}} // no part of the authority or of this test
	p.auth = p.authorityOver()
	p.installOver()
	p.await("A and B READY", func() bool {
		return p.serves[0].node.Replication().Ready() == nil && p.serves[1].node.Replication().Ready() == nil
	})
	p.await("the first write", func() bool { return p.serves[0].node.Replication().FirstWriteWait() == nil })
	p.write(1)
	l := p.leadAt(1, nil)
	if err := l.reserves(60); err != nil {
		t.Fatal(err)
	}
	disk := stepsOnDisk(t, c)
	l.noWord(participant.StepGate, 2)
	for _, step := range liveSteps {
		if n, err := l.asks(step, 1); err != nil || n.Action != participant.AskAnswered {
			t.Fatalf("step %d: %+v, %v", step, n, err)
		}
	}
	l.noWord(participant.StepRights, 2)
	if now := stepsOnDisk(t, c); now != disk {
		t.Fatalf("C wrote %s", now)
	}
	p.ends()
	p.moreAfter()
	p.published = true
	p.serveCluster.stop()
	daemon.ends(t)
	l.closed(1, p.journalsOf(1))
}
