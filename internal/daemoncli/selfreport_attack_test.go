package daemoncli

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/fsapi"
)

// TestStopDuringALookAtManyFiles: the daemon answers while the look at a large directory
// runs, stops at once in the middle of it, and leaves nothing behind that reads on.
func TestStopDuringALookAtManyFiles(t *testing.T) {
	c, _ := nfsFixture(t, func(*Config) {})
	earlier := filepath.Join(workspacesDir(c), "earlier")
	for d := range 60 {
		dir := filepath.Join(earlier, fmt.Sprint(d))
		if err := os.MkdirAll(dir, 0o700); err != nil {
			t.Fatal(err)
		}
		for i := range 500 {
			if err := os.WriteFile(filepath.Join(dir, fmt.Sprint(i)), nil, 0o600); err != nil {
				t.Fatal(err)
			}
		}
	}
	local, err := openLocal(t.Context(), c)
	if err != nil {
		t.Fatal(err)
	}
	r := startSelfReport(c, local)
	begin := time.Now()
	r.usage()
	r.host()
	if took := time.Since(begin); took > 200*time.Millisecond {
		t.Errorf("an answer took %s", took)
	}
	begin = time.Now()
	r.close()
	if took := time.Since(begin); took > 900*time.Millisecond {
		t.Errorf("the stop took %s", took)
	}
	select {
	case <-r.done:
	default:
		t.Error("the look goes on")
	}
	if err := local.close(); err != nil {
		t.Error(err)
	}
}

// TestQuestionAfterTheVolumeIsClosed: a question that was left behind wakes up when the
// volume's directories are closed already.
func TestQuestionAfterTheVolumeIsClosed(t *testing.T) {
	c, _ := nfsFixture(t, func(*Config) {})
	local, err := openLocal(t.Context(), c)
	if err != nil {
		t.Fatal(err)
	}
	space, look := local.roots[0].Space, newDiskLook(c, local)
	service := local.service
	if err := local.close(); err != nil {
		t.Fatal(err)
	}
	if s, err := space(context.Background()); err == nil {
		t.Errorf("a closed directory answers %+v", s)
	}
	if _, err := look.take(context.Background()); err != nil {
		t.Errorf("the look: %v", err)
	}
	if _, known := service.UsedBytes(); !known {
		t.Error("the used bytes are not known after the end")
	}
}

// TestDiskLookEqualsDu holds the sum to that of another program, with holes and links.
func TestDiskLookEqualsDu(t *testing.T) {
	c, _ := nfsFixture(t, func(*Config) {})
	local, err := openLocal(t.Context(), c)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = local.close() }()
	info := local.service.FrontendInfo()
	for i := range 5 {
		made := send(t, local, fsapi.Command{Operation: fsapi.Create, Parent: info.Root, Name: fmt.Sprint(i), Mode: 0o600, Flags: fsapi.OpenFlags{Access: fsapi.ReadWrite, Create: true, Exclusive: true}})
		send(t, local, fsapi.Command{Operation: fsapi.Write, Handle: made.Handle, Offset: int64(i) << 13, Data: []byte(strings.Repeat("x", 3000))})
	}
	du := func() (n uint64) {
		out, err := exec.Command("du", "-s", "--block-size=512", workspacesDir(c), sourcePath(c), local.paths[1]).Output()
		if err != nil {
			t.Fatal(err)
		}
		for line := range strings.Lines(string(out)) {
			var k uint64
			if _, err := fmt.Sscan(line, &k); err != nil {
				t.Fatal(err)
			}
			n += k * 512
		}
		return n
	}
	var use diskUse
	for range 20 { // the committer may write between the two
		before := du()
		if use, err = newDiskLook(c, local).take(t.Context()); err != nil {
			t.Fatal(err)
		}
		if after := du(); before <= use.data+use.history && use.data+use.history <= after || before == after && use.data+use.history == before {
			return
		}
		time.Sleep(50 * time.Millisecond)
	}
	t.Errorf("the look has %+v, du %d", use, du())
}
