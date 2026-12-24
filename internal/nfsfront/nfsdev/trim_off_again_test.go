package nfsdev

import (
	"bytes"
	"context"
	"os/exec"
	"path/filepath"
	"testing"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/nfsbudget"
	"git.buetow.org/homelabfs/internal/storage"
)

// TestTrimOffAgainKillReopens (task rc5): a volume that was trimmed runs with
// Trim off and Reuse on, takes large writes and is killed. Only the pace of Trim
// keeps the suffix after the kept checkpoint within the redo bound (R5), and a
// volume with a floor has no genesis to fall back to. All sizes are those of
// nfs-serve's default budget. The copy of the running volume is what a SIGKILL
// leaves: every write was acknowledged before it. "Trim stays on" is the control.
func TestTrimOffAgainKillReopens(t *testing.T) {
	trimming := func(ctx context.Context, dir string, b nfsbudget.Budget) (*Volume, error) {
		return OpenTrimming(ctx, dir, b, TrimSizes{})
	}
	// The way out of the refusal, which shows that nothing is lost.
	doubled := func(ctx context.Context, dir string, b nfsbudget.Budget) (*Volume, error) {
		return OpenTrimming(ctx, dir, b, TrimSizes{IntervalBytes: 2 * storage.DefaultIntervalBytes})
	}
	type opener func(context.Context, string, nfsbudget.Budget) (*Volume, error)
	for _, tc := range []struct {
		name   string
		writes int
		run    opener
	}{
		{"short of the bound", 1500, OpenReusing},
		{"past the bound", 2700, OpenReusing},
		{"Trim stays on", 2700, trimming},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := trimmedVolume(t)
			v, err := tc.run(t.Context(), dir, nfsbudget.Default())
			if err != nil {
				t.Fatalf("the start on the trimmed volume: %v", err)
			}
			defer func() { _ = v.Close() }()
			h := openKept(t, v)
			for i := range tc.writes {
				request(t, v, fsapi.Command{Operation: fsapi.Write, Handle: h, Data: block(i)})
			}
			for _, next := range []struct {
				name string
				open opener
			}{{"Trim off", OpenReusing}, {"Trim on", trimming}, {"a doubled interval, which only code can set", doubled}} {
				killed := filepath.Join(t.TempDir(), "vol")
				if out, err := exec.Command("cp", "-a", dir, killed).CombinedOutput(); err != nil {
					t.Fatalf("%v: %s", err, out)
				}
				again, err := next.open(t.Context(), killed, nfsbudget.Default())
				if err != nil {
					t.Errorf("the start after the kill, %s: %v", next.name, err)
					continue
				}
				want := block(tc.writes - 1)
				if got := request(t, again, fsapi.Command{Operation: fsapi.Read, Handle: openKept(t, again), Size: int64(len(want))}); !bytes.Equal(got.Data, want) {
					t.Errorf("%s: the last acknowledged write is not there", next.name)
				}
				if err := again.Close(); err != nil {
					t.Error(err)
				}
			}
		})
	}
}

// trimmedVolume is a cleanly stopped volume whose journal was trimmed.
func trimmedVolume(t *testing.T) string {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "vol")
	if err := Init(t.Context(), dir, 0o755); err != nil {
		t.Fatal(err)
	}
	v, err := OpenTrimming(t.Context(), dir, nfsbudget.Default(), TrimSizes{})
	if err != nil {
		t.Fatal(err)
	}
	h := create(t, v, "kept").Handle
	for i := 0; v.Service.Trim().Trims == 0; i++ {
		request(t, v, fsapi.Command{Operation: fsapi.Write, Handle: h, Data: block(i)})
	}
	if err := v.Close(); err != nil {
		t.Fatal(err)
	}
	return dir
}

func openKept(t *testing.T, v *Volume) fsapi.OpenHandle {
	t.Helper()
	id := request(t, v, fsapi.Command{Operation: fsapi.Lookup, Parent: v.Info.Root, Name: "kept"}).Attr.Object
	return request(t, v, fsapi.Command{Operation: fsapi.Open, Object: id, Flags: fsapi.OpenFlags{Access: fsapi.ReadWrite}}).Handle
}
