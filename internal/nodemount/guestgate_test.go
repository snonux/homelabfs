//go:build linux

package nodemount

import (
	"encoding/json"
	"errors"
	"flag"
	"io"
	"log/slog"
	"net/netip"
	"os"
	"strings"
	"testing"
	"testing/synctest"
	"time"
)

// TestGuestgateTool is no test. tools/lab/test_guestgate_runner.py runs it as
// guestgate-mount (its first arguments, its JSON line and its exit status), so
// that the driver of the guest gate meets the real Manager, its records and its
// refusals, on this package's fake guest. NODEMOUNT_GUESTGATE names the file that
// keeps the guest's mount table from one command to the next;
// NODEMOUNT_GUESTGATE_BUSY=1 lets every umount answer EBUSY.
func TestGuestgateTool(t *testing.T) {
	file := os.Getenv("NODEMOUNT_GUESTGATE")
	if file == "" {
		t.Skip("only a tool of tools/lab/test_guestgate_runner.py")
	}
	op := flag.Arg(0)
	f := flag.NewFlagSet(op, flag.PanicOnError)
	state, target := f.String("state", "", ""), f.String("target", "", "")
	volume, authority, stop := f.String("volume", "", ""), f.String("authority", "", ""), f.String("stop", "", "")
	stage, fileID := f.Uint64("stage", 0, ""), f.Uint64("file-id", 0, "")
	f.Duration("wait", 0, "")
	_ = f.Parse(flag.Args()[1:])

	var guest struct {
		Table []mountEntry
		Next  int
		Inode uint64
	}
	if raw, err := os.ReadFile(file); err == nil {
		if err := json.Unmarshal(raw, &guest); err != nil {
			t.Fatal(err)
		}
	}
	const server = "172.31.254.1"
	var r Record
	var err error
	synctest.Test(t, func(t *testing.T) {
		k := newKernel(t)
		k.table, k.nextID, k.inode = guest.Table, 100+guest.Next, max(guest.Inode, *fileID)
		k.mutate = func(e *mountEntry) {
			for i, o := range e.SBOptions {
				if strings.HasPrefix(o, "addr=") {
					e.SBOptions[i] = "addr=" + server
				}
			}
		}
		k.umounts = []step{{took: 100 * time.Millisecond}}
		if os.Getenv("NODEMOUNT_GUESTGATE_BUSY") == "1" {
			k.umounts = busySteps(100)
		}
		k.serve(AnswerServing, *authority, StopKind(*stop))
		m, oerr := open(Config{StateDir: *state, Server: netip.MustParseAddr(server), Export: k,
			Log: slog.New(slog.NewTextHandler(io.Discard, nil))}, k.system(), k)
		if oerr != nil {
			t.Fatal(oerr)
		}
		id := Identity{Volume: *volume, View: "gate", Stage: *stage}
		if op == "stage" {
			r, err = m.Stage(t.Context(), StageRequest{ID: id, Target: *target, Port: 32049, FileID: *fileID})
		} else {
			r, err = m.Unmount(t.Context(), *target, id)
		}
		_ = m.Close()
		guest.Table, guest.Next, guest.Inode = k.table, k.nextID-100, k.inode
		time.Sleep(time.Hour) // of fake time: every child has ended
	})
	raw, merr := json.Marshal(guest)
	out := map[string]any{"op": op, "ok": err == nil, "record": r}
	var e *Error
	if errors.As(err, &e) {
		out["reason"], out["error"] = e.Reason, err.Error()
	}
	if err := errors.Join(merr, os.WriteFile(file, raw, 0o600), json.NewEncoder(os.Stdout).Encode(out)); err != nil {
		t.Fatal(err)
	}
	if err != nil {
		os.Exit(1)
	}
}
