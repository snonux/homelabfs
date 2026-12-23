//go:build linux

package main

import (
	"bytes"
	"context"
	"io"
	"os"
	"strings"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/nodemount"
)

type fake struct {
	errs   []error
	calls  int
	staged nodemount.StageRequest
}

func (f *fake) next() error {
	err := f.errs[min(f.calls, len(f.errs)-1)]
	f.calls++
	return err
}

func (f *fake) Stage(_ context.Context, q nodemount.StageRequest) (nodemount.Record, error) {
	f.staged = q
	return nodemount.Record{ID: q.ID}, f.next()
}

func (f *fake) Unmount(_ context.Context, _ string, id nodemount.Identity) (nodemount.Record, error) {
	return nodemount.Record{ID: id}, f.next()
}

func because(reason string) error {
	return &nodemount.Error{Code: nodemount.CodeUnavailable, Reason: reason}
}

func opts(t *testing.T, op string, more ...string) options {
	t.Helper()
	o, err := parse(append([]string{op, "--state", "/s", "--target", "/t", "--volume", "g8", "--stage", "3", "--authority", "life-2", "--stop", "killed"}, more...), io.Discard)
	if err != nil {
		t.Fatal(err)
	}
	return o
}

func TestUmountWaitsForTheSuperblockOnly(t *testing.T) {
	for _, c := range []struct {
		name  string
		errs  []error
		calls int
		ok    bool
	}{
		{"at once", []error{nil}, 1, true},
		{"late page", []error{because("superblock-alive"), because("superblock-alive"), nil}, 3, true},
		{"umount still runs", []error{because("umount-running"), nil}, 2, true},
		// Another call would be another umount attempt after the window.
		{"gave up busy", []error{because("umount-busy"), nil}, 1, false},
		{"failed", []error{because("umount-failed"), nil}, 1, false},
	} {
		f := &fake{errs: c.errs}
		out := perform(t.Context(), f, opts(t, "umount"), time.Millisecond)
		if f.calls != c.calls || out.OK != c.ok || !out.OK && out.Reason == "" || out.Record.ID.Stage != 3 {
			t.Errorf("%s: %d calls, %+v", c.name, f.calls, out)
		}
	}
}

func TestUmountWaitIsBounded(t *testing.T) {
	f := &fake{errs: []error{because("superblock-alive")}}
	began := time.Now()
	out := perform(t.Context(), f, opts(t, "umount", "--wait", "50ms"), 5*time.Millisecond)
	if out.OK || out.Reason != "superblock-alive" || time.Since(began) > 5*time.Second {
		t.Fatalf("%+v after %v", out, time.Since(began))
	}
}

func TestStageAsksOnce(t *testing.T) {
	f := &fake{errs: []error{because("superblock-alive"), nil}}
	out := perform(t.Context(), f, opts(t, "stage", "--file-id", "7"), time.Millisecond)
	if out.OK || f.calls != 1 || f.staged.Port != port || f.staged.FileID != 7 || f.staged.ID.View != view {
		t.Fatalf("%d calls, %+v, %+v", f.calls, f.staged, out)
	}
}

func TestUsage(t *testing.T) {
	good := []string{"umount", "--state", "/s", "--target", "/t", "--volume", "g8", "--stage", "3", "--authority", "a", "--stop", "clean"}
	if _, err := parse(good, io.Discard); err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{nil, {"mount"}, good[:len(good)-2], append([]string{"stage"}, good[1:]...),
		append(good[:len(good)-1:len(good)-1], "tidy"), append(good[:len(good):len(good)], "extra")} {
		var stderr bytes.Buffer
		if code := run(args, io.Discard, &stderr); code != 2 || !strings.Contains(stderr.String(), "usage: guestgate-mount") {
			t.Errorf("%q: status %d, %s", args, code, stderr.String())
		}
	}
}

// Without a private namespace nodemount opens here too; in any other place it
// refuses. Either way no mount is made: stage is never reached without a server.
func TestOpenFailureIsReported(t *testing.T) {
	dir := t.TempDir()
	if err := os.Chmod(dir, 0o777); err != nil { // refused: others can write to it
		t.Fatal(err)
	}
	var stdout, stderr bytes.Buffer
	code := run([]string{"umount", "--state", dir, "--target", "/nowhere", "--volume", "g8", "--stage", "1", "--authority", "a", "--stop", "clean"}, &stdout, &stderr)
	if code != 1 || !strings.Contains(stderr.String(), "FAIL") || stdout.Len() != 0 {
		t.Fatalf("status %d, stdout %q, stderr %q", code, stdout.String(), stderr.String())
	}
}
