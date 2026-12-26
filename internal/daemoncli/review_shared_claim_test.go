//go:build linux

package daemoncli

import (
	"encoding/json"
	"strings"
	"testing"

	"git.buetow.org/homelabfs/internal/csirecord"
)

// Leave a real ROX record for a cold supervisor without starting a listener.
func reviewReaderRig(t *testing.T, shared bool) *csiRig {
	t.Helper()
	r := newCSIRig(t)
	if shared {
		r.claims = csirecord.NewMemoryClaims(csiTestCluster)
		if err := csirecord.ProvisionClaim(t.Context(), csirecord.SharedReaders(r.claims), r.volume); err != nil {
			t.Fatal(err)
		}
	}
	r.file.SharedReaders = shared
	r.readOnlyView(true)
	r.init()
	h, err := openCSI(t.Context(), r.c)
	if err != nil {
		t.Fatal(err)
	}
	a := csirecord.Authority{Incarnation: h.records.Incarnation(), Epoch: 1, Closure: strings.Repeat("cd", 32)}
	req := csirecord.StageRequest{Volume: r.volume, View: r.file.View, Boot: csiTestBoot, Mode: csirecord.MultiNodeReaderOnly, Authority: a}
	_, err = h.records.Stage(t.Context(), req, a)
	if closeErr := h.close(); closeErr != nil {
		t.Error(closeErr)
	}
	if err != nil {
		t.Fatal(err)
	}
	return r
}

// SIGTERM is refused with a stage. A wrong initial setting must therefore
// leave a way to restore the matching setting by SIGHUP.
func TestReviewReaderColdRepair(t *testing.T) {
	for _, shared := range []bool{false, true} {
		t.Run(map[bool]string{true: "shared", false: "exclusive"}[shared], func(t *testing.T) {
			r := reviewReaderRig(t, shared)
			r.putView(func(f *csiFile) { f.SharedReaders = !shared })
			s, _ := inProcess(t, r)
			if _, err := s.check(t.Context()); err == nil {
				t.Error("wrong sharing passed the cold start check")
			}
			r.save()
			if _, err := s.check(t.Context()); err != nil {
				t.Errorf("restored file cannot restart the stage: %v", err)
			}
		})
	}
}

// A different sharing policy with identical ports and read_only is still
// a different claim format. Catch the change between supervisor and daemon.
func TestReviewReaderReady(t *testing.T) {
	r := reviewReaderRig(t, true)
	s, _ := inProcess(t, r)
	line := map[string]any{"listen": s.n.listen, "client": s.n.client, "volume_id": r.c.VolumeID, "csi_listen": "api", "csi_dir": s.rec.id, "read_only": true}
	check := func() error {
		raw, err := json.Marshal(line)
		if err != nil {
			t.Fatal(err)
		}
		return s.checkReady(raw)
	}
	if err := check(); err == nil {
		t.Error("ready omitted the supervised sharing mode")
	}
	line["shared_readers"] = true
	if err := check(); err != nil {
		t.Fatal(err)
	}
}

func TestReviewReaderEndable(t *testing.T) {
	r := reviewReaderRig(t, true)
	r.putView(func(f *csiFile) { f.SharedReaders = false })
	s, _ := inProcess(t, r)
	h := &csiHost{file: s.rec.file}
	if err := s.endableFile(t.Context(), h); err != nil {
		t.Fatal(err)
	}
	if !h.file.SharedReaders || !h.file.ReadOnly {
		t.Fatal("refusing host cannot unstage shared reader")
	}
	if err := s.checkView(r.file, nil); err == nil {
		t.Fatal("changed sharing mode without a recorded stage")
	}
}
