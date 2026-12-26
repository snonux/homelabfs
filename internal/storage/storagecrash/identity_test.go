package storagecrash

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/failpoint"
)

// Task 4d5: a power cut between the creation of an object's identity.json
// and its fsync. A SIGKILL keeps what was written, so the case is killed
// right after the file is complete (storage.object-identity) and the file
// is then made what a cut can leave.

// cutIdentity finds the identity.json that the kill followed: the newest
// one, whose object has no payload yet.
func cutIdentity(v volume) (string, error) {
	all, err := filepath.Glob(filepath.Join(workspaceDir(v.Base, latestWorkspace(v.Base)), "data", "objects", "*", "*", "identity.json"))
	if err != nil {
		return "", err
	}
	found, at := "", time.Time{}
	for _, p := range all {
		info, err := os.Stat(p)
		if err != nil {
			return "", err
		}
		if info.ModTime().After(at) {
			found, at = p, info.ModTime()
		}
	}
	if found == "" || fileExists(filepath.Join(filepath.Dir(found), "payload")) {
		return "", fmt.Errorf("the newest identity %q is not one the kill followed", found)
	}
	return found, nil
}

var identityCuts = map[string]func(p string) error{
	"empty":             func(p string) error { return os.Truncate(p, 0) },
	"short":             func(p string) error { return os.Truncate(p, 40) },
	"missing":           os.Remove,
	"directory missing": func(p string) error { return os.RemoveAll(filepath.Dir(p)) },
}

// identityCases are the kills: during the workload, and in the redo of a
// start that is itself cut (pass 1 of a floored redo).
func identityCases() map[string]crashCase {
	live := crashCase{Hook: failpoint.StorageObjectIdentity, Nth: 9, Arm: armLive, Seed: 1, Ops: 60, Reuse: true, Lockstep: true, Reopen: reopenReused}
	trimmed := live
	trimmed.Nth, trimmed.Ops, trimmed.Trim = 20, 120, true
	// The entry is killed before the apply of the last create (op 112), so
	// only the redo makes that object's files.
	redo := redoCase(armRedo2, failpoint.StorageObjectIdentity, 1, "", nil)
	redo.EntryLabel, redo.EntryHold = "create", 111
	redo.Reopen = reopenReused
	return map[string]crashCase{"live": live, "live with trim": trimmed, "in the redo with trim": redo}
}

// TestCutIdentityReopens: the next start reuses the kept store and serves
// every acknowledged command and the create whose frame is durable.
func TestCutIdentityReopens(t *testing.T) {
	for at, c := range identityCases() {
		for state, change := range identityCuts {
			t.Run(at+"/"+state, func(t *testing.T) {
				t.Parallel()
				c := c // the states of one case run beside each other, each with its own Expect
				c.Expect = func(v volume) error {
					p, err := cutIdentity(v)
					if err != nil {
						return err
					}
					return change(p)
				}
				if r := runCase(t, c, false); r.outcome != outApplied || r.err != nil {
					t.Fatalf("%s: %v", r.outcome, r.err)
				}
			})
		}
	}
}

// TestDamagedIdentityIsRefused: a complete file with other contents is
// damage. Without a floor the start rebuilds in a new workspace and keeps
// the refused one; with Trim it does not open.
func TestDamagedIdentityIsRefused(t *testing.T) {
	damaged := func(t *testing.T, name string) (volume, string) {
		c := identityCases()[name]
		v := format(t, t.TempDir())
		v.Reuse, v.Trim = true, c.Trim
		if rep, err := crash(t, v, c); err != nil || !rep.killed {
			t.Fatalf("killed %v, %v", rep.killed, err)
		}
		p, err := cutIdentity(v)
		if err != nil {
			t.Fatal(err)
		}
		raw, err := os.ReadFile(p)
		if err != nil {
			t.Fatal(err)
		}
		writeAtPath(t, p, int64(len(raw)/2), []byte{raw[len(raw)/2] ^ 1})
		return v, p
	}
	t.Run("trim", func(t *testing.T) {
		t.Parallel()
		v, p := damaged(t, "live with trim")
		startRefusedKept(t, v, "immutable artifact conflict", p)
	})
	t.Run("no trim", func(t *testing.T) {
		t.Parallel()
		v, p := damaged(t, "live")
		before, err := os.ReadFile(p)
		if err != nil {
			t.Fatal(err)
		}
		n, err := reopenReuse(t, v, false)
		if err != nil {
			t.Fatal(err)
		}
		defer n.close()
		if err = checkReuse(n, reopenRebuilt); err != nil || !strings.Contains(n.service.Reuse().Refused, "immutable artifact conflict") {
			t.Fatalf("%v: %+v", err, n.service.Reuse())
		}
		if after, err := os.ReadFile(p); err != nil || string(after) != string(before) {
			t.Fatal(fmt.Errorf("the damaged file changed: %w", err))
		}
	})
}
