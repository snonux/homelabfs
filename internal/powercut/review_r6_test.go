package powercut

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"testing"

	"git.buetow.org/homelabfs/internal/failpoint"
	"git.buetow.org/homelabfs/internal/nfsfront/nfsdev"
)

// The review of the trim window r6 (REVIEW-rc5-r6.md) looks at its evidence with its seeds.
// HFS_R6 is the evidence directory; without it both tests are skipped.

type r6Round struct {
	r Round
	a Acks
	v []Result
}

func r6(t *testing.T) []r6Round {
	dir := os.Getenv("HFS_R6")
	if dir == "" {
		t.Skip("HFS_R6")
	}
	var out []r6Round
	for n := 1; n <= 12; n++ {
		var x r6Round
		d := filepath.Join(dir, fmt.Sprintf("cut-%02d", n))
		for f, to := range map[string]any{"round.json": &x.r, "acks.json": &x.a, "verify.json": &x.v} {
			if err := ReadJSON(filepath.Join(d, f), to); err != nil {
				t.Fatal(err)
			}
		}
		out = append(out, x)
	}
	return out
}

// TestR6Blocks computes what stood in each block behind a rebuild from the script alone: the
// file is followed through its renames, and the sum of the reported version has to be that
// of the evidence. Not used: BlockReport.history, .compare.
func TestR6Blocks(t *testing.T) {
	for _, x := range r6(t) {
		for _, res := range x.v {
			b := res.Block
			if b == nil {
				continue
			}
			var job Job
			for _, j := range x.r.Jobs {
				if j.Name == res.Job {
					job = j
				}
			}
			// object numbers behind the names, and each version of the block of each object
			type ver struct {
				cmd int
				sum string
			}
			s, names, vers, next := NewScript(job.Seed), map[string]int{}, map[int][]ver{}, 0
			target := 0
			for cmd := 1; cmd <= res.At; cmd++ {
				o := s.Next()
				switch o.Kind {
				case "create":
					next++
					names[o.Name] = next
				case "rename":
					names[o.To] = names[o.Name]
					delete(names, o.Name)
				}
				if cmd == b.Command {
					target = names[o.Name]
					if o.Name != b.File || o.Kind != "write" && o.Kind != "truncate" {
						t.Errorf("round %d %s: command %d is %s %s, not %s", x.r.Number, res.Job, cmd, o.Kind, o.Name, b.File)
					}
				}
				if o.Kind == "create" || o.Kind == "write" || o.Kind == "truncate" {
					block := make([]byte, 4096)
					f := s.Model()[o.Name]
					if at := int(b.Block) * 4096; at < len(f) {
						copy(block, f[at:])
					}
					h := sha256.Sum256(block)
					sum, id := hex.EncodeToString(h[:]), names[o.Name]
					if v := vers[id]; len(v) == 0 || v[len(v)-1].sum != sum {
						vers[id] = append(vers[id], ver{cmd, sum})
					}
				}
			}
			var hits []int
			atCheckpoint, after := 0, 0
			for _, v := range vers[target] {
				if v.sum == b.SHA256 {
					hits = append(hits, v.cmd)
				}
				if v.cmd <= b.Checkpoint {
					atCheckpoint = v.cmd
				}
			}
			for _, v := range vers[target] {
				if len(hits) > 0 && v.cmd > hits[len(hits)-1] && after == 0 {
					after = v.cmd
				}
			}
			t.Logf("round %d %s: block %d of %s: sum of the evidence is that of command %v; version at checkpoint %d is that of command %d; next to change it: %d; synced command %d, through frame %d; evidence says %s %v, rewritten %d at %d",
				x.r.Number, res.Job, b.Block, b.File, hits, b.Checkpoint, atCheckpoint, after, x.a.Synced[res.Job], x.a.SyncedThrough[res.Job], b.Found, b.Parts, b.Rewritten, b.RewrittenAt)
			if len(hits) != 1 || hits[0] != b.Parts[0] || after != b.Rewritten || (b.Found == BlockCheckpointed) != (hits[0] == atCheckpoint) {
				t.Errorf("round %d %s does not fit", x.r.Number, res.Job)
			}

			// The frame numbers: the same commands on a volume of this container.
			job.Dir = filepath.Join(t.TempDir(), "v")
			if err := nfsdev.Init(t.Context(), job.Dir, 0o700); err != nil {
				t.Fatal(err)
			}
			c, err := openVolume(t.Context(), job, nfsdev.GateOptions{})
			if err != nil {
				t.Fatal(err)
			}
			s = NewScript(job.Seed)
			for range res.At {
				if err := c.run(s.Next()); err != nil {
					t.Fatal(err)
				}
			}
			if err := c.v.Close(); err != nil {
				t.Fatal(err)
			}
			cs, err := journalCommands(job.Dir)
			if err != nil {
				t.Fatal(err)
			}
			at := cs[b.Command-1].sequence
			t.Logf("    here command %d is frame %d (evidence %d), command %d frame %d", b.Command, at, b.Sequence, x.a.Synced[res.Job], cs[x.a.Synced[res.Job]-1].sequence)
		}
	}
}

// TestR6FirstTrim runs each round's first-trim job with its own seed up to its point and
// counts what the trim had to take, and what a start on a copy of that state takes.
func TestR6FirstTrim(t *testing.T) {
	for _, x := range r6(t) {
		for _, job := range x.r.Jobs {
			if job.Case != CaseFirstTrim {
				continue
			}
			t.Run(fmt.Sprintf("round%02d", x.r.Number), func(t *testing.T) {
				t.Parallel()
				acked := x.a.Count[job.Name]
				job.Dir = filepath.Join(t.TempDir(), "v")
				if err := nfsdev.Init(t.Context(), job.Dir, 0o700); err != nil {
					t.Fatal(err)
				}
				pw := &writer{out: io.Discard, confirmed: map[string]int{job.Name: maxOps}, armed: make(chan struct{})}
				s, err := pw.withoutTrim(t.Context(), job)
				if err != nil {
					t.Fatal(err)
				}
				reg, ctl := failpoint.NewForTesting()
				a, err := ctl.Enable(failpoint.Name(job.Point), failpoint.Rule{Action: failpoint.Block, Nth: 1})
				if err != nil {
					t.Fatal(err)
				}
				all, _ := journalFiles(job.Dir)
				copied := filepath.Join(t.TempDir(), "copy")
				at := make(chan string, 1)
				go func() {
					<-a.Triggered()
					files, _ := journalFiles(job.Dir)
					err := os.CopyFS(copied, os.DirFS(job.Dir))
					if err == nil {
						err = private(copied)
					}
					at <- fmt.Sprintf("%d segment files before the start with Trim, %d at %s (copy: %v)", len(all), len(files), job.Point, err)
					a.Release()
				}()
				c, err := openVolume(t.Context(), job, nfsdev.GateOptions{Failpoints: reg})
				if err != nil {
					t.Fatal(err)
				}
				n := job.MinAcks
				for ; c.v.Service.Trim().Trims == 0 && n < 2000; n++ {
					if err := c.run(s.Next()); err != nil {
						t.Fatal(err)
					}
				}
				said, took := <-at, c.v.Service.Trim().Removed
				_ = c.v.Close()
				j2 := job
				j2.Dir = copied
				first, _ := firstFrame(copied)
				c2, err := openVolume(t.Context(), j2, nfsdev.GateOptions{})
				if err != nil {
					t.Fatal(err)
				}
				removed := c2.v.Service.Trim().Removed
				_ = c2.v.Close()
				t.Logf("%s; trim done by command %d (evidence: %d acknowledged); the first trim takes %d; a start on the copy: first frame %d, removes %d", said, n, acked, took, first, removed)
				if !severalUnlinks(first, removed) {
					t.Errorf("no second segment")
				}
			})
		}
	}
}
