package daemoncli

import (
	"bytes"
	"io/fs"
	"os"
	"path/filepath"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/fsservice"
)

// TestDaemonRunsBackgroundPass (storage step S4a A6, plan
// docs/design/Storage-core-S4-plan.md 6): the daemon's own open path
// (openLocal) starts the store's background checksum pass with the period
// of its configuration. A pass completes over a written file; after one
// payload byte is flipped under the data root, a later pass confirms the
// mismatch and the volume stops serving with payload-check-failed.
func TestDaemonRunsBackgroundPass(t *testing.T) {
	c, _ := fixtureConfig(t)
	c.PassPeriodMS = 20
	if _, err := initVolume(t.Context(), c); err != nil {
		t.Fatal(err)
	}
	local, err := openLocal(t.Context(), c)
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := local.close(); err != nil {
			t.Error(err)
		}
	}()
	root := local.service.FrontendInfo().Root
	created := send(t, local, fsapi.Command{Operation: fsapi.Create, Parent: root, Name: "checked", Mode: 0o644, Flags: fsapi.OpenFlags{Access: fsapi.ReadWrite, Create: true, Exclusive: true}})
	data := make([]byte, 8192)
	for i := range data {
		data[i] = byte(i)
	}
	send(t, local, fsapi.Command{Operation: fsapi.Write, Handle: created.Handle, Data: data})
	send(t, local, fsapi.Command{Operation: fsapi.Release, Handle: created.Handle})
	waitStatus(t, local.service, "a completed pass", func(s fsservice.Status) bool { return s.Pass.Passes >= 1 && s.Pass.Last.Verified >= 1 })

	payload := ""
	err = filepath.WalkDir(local.paths[2], func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if info, e := d.Info(); e == nil && d.Name() == "payload" && info.Size() == int64(len(data)) {
			payload = p
		}
		return nil
	})
	if err != nil || payload == "" {
		t.Fatalf("payload of the written file under %s: %q, %v", local.paths[2], payload, err)
	}
	f, err := os.OpenFile(payload, os.O_RDWR, 0)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = f.WriteAt([]byte{data[100] ^ 0xff}, 100); err != nil {
		t.Fatal(err)
	}
	if err = f.Close(); err != nil {
		t.Fatal(err)
	}
	waitStatus(t, local.service, "blocked by the pass", func(s fsservice.Status) bool {
		return s.State == fsservice.Blocked && s.WaitReason == "payload-check-failed" && s.Pass.Blocked != ""
	})
	if cause, final := local.service.FinalRefusal(); !final || cause != fsapi.IO {
		t.Fatalf("a volume the pass blocked is not a final IO refusal: %v %v", cause, final)
	}
}

// TestDaemonPassChecksIndex (storage step S4b B7, plan 6): through the
// daemon's own open path, the pass recounts the committed catalog against
// the checkpoint record. A start commits the loaded catalog (the root's
// obj record); after one byte of that record's key is flipped in index.db
// a later pass confirms the mismatch and the volume stops serving with
// index-check-failed.
func TestDaemonPassChecksIndex(t *testing.T) {
	c, _ := fixtureConfig(t)
	c.PassPeriodMS = 20
	if _, err := initVolume(t.Context(), c); err != nil {
		t.Fatal(err)
	}
	local, err := openLocal(t.Context(), c)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = local.close() }() // a blocked store may refuse its close
	waitStatus(t, local.service, "a pass over the committed catalog", func(s fsservice.Status) bool {
		return s.Pass.Passes >= 1 && s.Pass.Last.CatalogEpoch >= 1
	})
	root := local.service.FrontendInfo().Root
	path := filepath.Join(local.paths[2], "index.db")
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	at := bytes.Index(raw, root.Allocation[:])
	if at < 0 {
		t.Fatalf("root's obj key not found in %s", path)
	}
	f, err := os.OpenFile(path, os.O_RDWR, 0)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = f.WriteAt([]byte{raw[at+15] ^ 0xff}, int64(at+15)); err != nil {
		t.Fatal(err)
	}
	if err = f.Close(); err != nil {
		t.Fatal(err)
	}
	waitStatus(t, local.service, "blocked by the pass", func(s fsservice.Status) bool {
		return s.State == fsservice.Blocked && s.WaitReason == "index-check-failed"
	})
}

// TestDaemonPassPeriodSetting: the period is a setting with a range; zero
// takes the default.
func TestDaemonPassPeriodSetting(t *testing.T) {
	c, file := fixtureConfig(t)
	for _, period := range []int64{-1, 9, 0, 10} {
		c.PassPeriodMS = period
		writeAllOrigin(t, file, c)
		loaded, err := loadConfig(t.Context(), file)
		if ok := period == 0 || period >= 10; (err == nil) != ok || err == nil && loaded.PassPeriodMS != period {
			t.Fatalf("pass_period_ms %d: %+v, %v", period, loaded.PassPeriodMS, err)
		}
	}
}

func waitStatus(t *testing.T, s *fsservice.Service, what string, ok func(fsservice.Status) bool) {
	t.Helper()
	deadline := time.Now().Add(20 * time.Second)
	for !ok(s.Status()) {
		if time.Now().After(deadline) {
			t.Fatalf("waited 20 s for %s: status %+v", what, s.Status())
		}
		time.Sleep(10 * time.Millisecond)
	}
}
