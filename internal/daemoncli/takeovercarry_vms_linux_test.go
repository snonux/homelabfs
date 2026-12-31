package daemoncli

import (
	"archive/tar"
	"bytes"
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"git.buetow.org/homelabfs/internal/fencebroker/brokerend"
	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/recovery/exclusion/approvals"
	"git.buetow.org/homelabfs/internal/recovery/exclusion/brokerfiles"
)

// carries brings each ask of the daemon at m to the fence host and the answer back, as a person or a script does, until ctx ends.
// dir is the folder of the exchange on the VM. It says what went wrong once, and goes on: a daemon waits and asks again.
func (x *takeoverVMs) carries(ctx context.Context, m int, dir string) {
	local, brought, said := x.t.TempDir(), map[string]bool{}, ""
	for ; ctx.Err() == nil; time.Sleep(time.Second) {
		err := x.carry(ctx, m, dir, local, brought)
		if err != nil && ctx.Err() == nil && err.Error() != said {
			said = err.Error()
			x.t.Logf("the carrier between %s and the fence host: %v", x.names[m], err)
		}
	}
}

func (x *takeoverVMs) carry(ctx context.Context, m int, dir, local string, brought map[string]bool) error {
	// A half written ask has another name (.new-*), and ls does not show it.
	out, err := x.vm(ctx, "ssh", x.names[m], "cd "+dir+"/ask 2>/dev/null && set -- $(ls) && [ $# -gt 0 ] && exec tar -cf - \"$@\"; exit 0").Output()
	if err != nil {
		return err
	}
	if err := unpackAsks(out, filepath.Join(local, "ask")); err != nil {
		return err
	}
	asks, _, err := brokerfiles.Waiting(ctx, local)
	if err == nil && len(asks) > 0 {
		err = x.runsBroker(ctx, local)
	}
	answers, e := os.ReadDir(filepath.Join(local, "answer"))
	if err = errors.Join(err, e); err != nil {
		return err
	}
	for _, a := range answers {
		if name := a.Name(); !brought[name] && !strings.HasPrefix(name, ".") {
			raw, err := os.ReadFile(filepath.Join(local, "answer", name)) //nolint:gosec // written by Serve
			if err != nil {
				return err
			}
			c := x.vm(ctx, "ssh", x.names[m], "umask 077; cd "+dir+"/answer && cat >.new-"+name+" && mv .new-"+name+" "+name)
			c.Stdin = bytes.NewReader(raw)
			if err := c.Run(); err != nil {
				return err
			}
			brought[name] = true
			x.t.Logf("the fence host answered %s", name)
		}
	}
	return nil
}

// brokerPapers is the folder of a person at the fence host: the plan of the attempt that goes on now, and the approvals.
type brokerPapers struct {
	dir     string
	attempt string // of the plan
	run     record.UUID
	sum     record.Hash
}

func (p *brokerPapers) plans() string     { return filepath.Join(p.dir, "plans.json") }
func (p *brokerPapers) approvals() string { return filepath.Join(p.dir, "approvals") }

// runsBroker is a person who gives "hfs-fence broker-run" at the fence host, with the asks in calls. Without a plan there is nothing to give it.
func (x *takeoverVMs) runsBroker(ctx context.Context, calls string) error {
	if x.papers.attempt == "" {
		return errors.New("something is asked, and no attempt has a plan")
	}
	out := &syncBuffer{}
	err := x.fences.Run(ctx, out, x.papers.plans(), calls, x.papers.approvals())
	x.t.Logf("broker-run: %v\n%s", err, out.String())
	return err
}

// plans has the plan of an attempt written from the inventory, as "hfs-fence plan" does. The plan of an attempt stays for each of its approvals.
func (x *takeoverVMs) plans(attempt string) {
	x.t.Helper()
	if x.papers.attempt == attempt {
		return
	}
	if x.papers.dir == "" {
		x.papers.dir = x.t.TempDir()
		if err := os.Mkdir(x.papers.approvals(), 0o700); err != nil {
			x.t.Fatal(err)
		}
	}
	x.runs++
	run := uuidN(76 + x.runs)
	id, err1 := fsapi.ParseUUID(attempt)
	targets, err2 := x.found.Targets(x.t.Context(), x.fences.Allowlist(), run)
	raw, sum, err3 := brokerend.EncodePlan(run, record.UUID(id), targets)
	if err := errors.Join(err1, err2, err3); err != nil {
		x.t.Fatal(err)
	}
	// The carrier may be reading the plan of the attempt before.
	if err := errors.Join(os.WriteFile(x.papers.plans()+".new", raw, 0o600), os.Rename(x.papers.plans()+".new", x.papers.plans())); err != nil {
		x.t.Fatal(err)
	}
	x.papers.attempt, x.papers.run, x.papers.sum = attempt, run, sum
}

// signs is the person who approves one stop: the paper comes to the host first.
func (x *takeoverVMs) signs(attempt string, number int, target approvals.Target) []byte {
	x.t.Helper()
	x.plans(attempt)
	raw, err := json.Marshal(approvals.Approval{Version: 1, Attempt: attempt, Number: number, Run: x.papers.run.String(), PlanSHA256: hex.EncodeToString(x.papers.sum[:]), Target: target})
	if err == nil {
		err = os.WriteFile(filepath.Join(x.papers.approvals(), attempt+"-"+strconv.Itoa(number)), raw, 0o600)
	}
	if err != nil {
		x.t.Fatal(err)
	}
	return raw
}

// unpackAsks writes the files of an archive that are not in dir yet.
func unpackAsks(archive []byte, dir string) error {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	for r := tar.NewReader(bytes.NewReader(archive)); len(archive) != 0; {
		h, err := r.Next()
		if errors.Is(err, io.EOF) {
			return nil
		}
		if err != nil {
			return err
		}
		name := filepath.Join(dir, filepath.Base(h.Name))
		if _, err := os.Lstat(name); !errors.Is(err, fs.ErrNotExist) {
			continue
		}
		raw, err := io.ReadAll(r)
		if err == nil {
			err = errors.Join(os.WriteFile(name+".part", raw, 0o600), os.Rename(name+".part", name))
		}
		if err != nil {
			return err
		}
	}
	return nil
}
