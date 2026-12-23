package daemoncli

import (
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"git.buetow.org/homelabfs/internal/failpoint"
	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/fsservice"
	"git.buetow.org/homelabfs/internal/journal/segment"
)

// Task 9c5: volume-repair-tail as an operator runs it, and the runbook page.

func tailFile(i int) (name string, data []byte) {
	return fmt.Sprintf("acknowledged-%03d", i), bytes.Repeat([]byte{byte(i + 1)}, 32<<10)
}

// writeTailFiles writes n acknowledged files.
func writeTailFiles(t *testing.T, c Config, n int) {
	t.Helper()
	l, err := openLocal(t.Context(), c)
	if err != nil {
		t.Fatal(err)
	}
	for i := range n {
		name, data := tailFile(i)
		h := send(t, l, fsapi.Command{Operation: fsapi.Create, Parent: l.service.FrontendInfo().Root, Name: name, Mode: 0o600, Flags: fsapi.OpenFlags{Access: fsapi.ReadWrite, Create: true, Exclusive: true}}).Handle
		send(t, l, fsapi.Command{Operation: fsapi.Write, Handle: h, Data: data})
		send(t, l, fsapi.Command{Operation: fsapi.Release, Handle: h})
	}
	if err = l.close(); err != nil {
		t.Fatal(err)
	}
}

// requireTailFiles starts the volume and reads them back.
func requireTailFiles(t *testing.T, c Config, n int) {
	t.Helper()
	l, err := openLocal(t.Context(), c)
	if err != nil {
		t.Fatal(err)
	}
	for i := range n {
		name, data := tailFile(i)
		o := send(t, l, fsapi.Command{Operation: fsapi.Lookup, Parent: l.service.FrontendInfo().Root, Name: name})
		h := send(t, l, fsapi.Command{Operation: fsapi.Open, Object: o.Attr.Object, Flags: fsapi.OpenFlags{Access: fsapi.ReadOnly}}).Handle
		if got := send(t, l, fsapi.Command{Operation: fsapi.Read, Handle: h, Size: 1 << 16}); !bytes.Equal(got.Data, data) {
			t.Fatalf("%s: %d bytes", name, len(got.Data))
		}
		send(t, l, fsapi.Command{Operation: fsapi.Release, Handle: h})
	}
	if err = l.close(); err != nil {
		t.Fatal(err)
	}
}

// openSegment is the path of the last segment and its bytes.
func openSegment(t *testing.T, c Config) (string, []byte) {
	t.Helper()
	files, err := filepath.Glob(filepath.Join(c.VolumeDir, "source", "segments", "*", "*", "*", "*", "owner", "*-open.hfj"))
	if err != nil || len(files) != 1 {
		t.Fatal(files, err)
	}
	raw, err := os.ReadFile(files[0])
	if err != nil {
		t.Fatal(err)
	}
	return files[0], raw
}

// halfFrame appends, synced, the first half of a frame as the owner would have
// written it next: the largest frame that is there with the next sequence.
func halfFrame(t *testing.T, c Config) {
	t.Helper()
	name, raw := openSegment(t, c)
	var largest []byte
	var sequence uint64
	for rest := raw; len(rest) > 0; {
		n := binary.BigEndian.Uint32(rest[20:])
		if sequence = binary.BigEndian.Uint64(rest[88:]); n > uint32(len(largest)) {
			largest = bytes.Clone(rest[:n])
		}
		rest = rest[n:]
	}
	binary.BigEndian.PutUint64(largest[88:], sequence+1)
	appendTo(t, name, largest[:len(largest)/2])
}

func appendTo(t *testing.T, name string, b []byte) {
	t.Helper()
	f, err := os.OpenFile(name, os.O_WRONLY|os.O_APPEND, 0)
	if err != nil {
		t.Fatal(err)
	}
	_, err = f.Write(b)
	if err = errors.Join(err, f.Sync(), f.Close()); err != nil {
		t.Fatal(err)
	}
}

// tornVolume is a volume with three files and half a frame.
func tornVolume(t *testing.T) (Config, string) {
	t.Helper()
	c, name := fixtureConfig(t)
	if _, err := initVolume(t.Context(), c); err != nil {
		t.Fatal(err)
	}
	writeTailFiles(t, c, 3)
	halfFrame(t, c)
	return c, name
}

// repairTailCLI runs the command and returns what it printed and its error.
func repairTailCLI(t *testing.T, config, confirm string) (string, error) {
	t.Helper()
	args := []string{"volume-repair-tail", "--config", config, "--disposable-validation"}
	if confirm != "" {
		args = append(args, "--confirm", confirm)
	}
	var out, logs bytes.Buffer
	err := Run(t.Context(), args, &out, &logs)
	if logs.Len() > 0 {
		t.Log(logs.String())
	}
	return out.String(), err
}

var planLine = regexp.MustCompile(`(?m)^plan: +([0-9a-f]{64})$`)

func planDigest(t *testing.T, output string) string {
	t.Helper()
	m := planLine.FindStringSubmatch(output)
	if m == nil {
		t.Fatalf("no plan in %q", output)
	}
	return m[1]
}

var tailVariables = []struct {
	pattern *regexp.Regexp
	name    string
}{
	{regexp.MustCompile(`[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}`), "UUID"},
	{regexp.MustCompile(`[0-9a-f]{64}`), "SHA256"},
	{regexp.MustCompile(`\b(s|e)?[0-9]{20}\b`), "${1}N"},
	{regexp.MustCompile(`\b(frame|bytes of frame|checkpoint) [0-9]+`), "$1 N"},
	{regexp.MustCompile(`\b[0-9]+ bytes`), "N bytes"},
	{regexp.MustCompile(`from [0-9]+ to`), "from N to"},
	{regexp.MustCompile(` at [0-9]+ of [0-9]+;`), " at N of N;"},
}

// inRunbook requires that the page shows said, with names for what differs from
// volume to volume.
func inRunbook(t *testing.T, c Config, said string) {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join("..", "..", "docs", "NFS-guest-path.md"))
	if err != nil {
		t.Fatal(err)
	}
	_, page, ok := strings.Cut(string(raw), "\n## Half a frame at the end of the journal\n")
	if !ok || !strings.Contains(fsservice.TailRunbook, "Half a frame at the end of the journal") {
		t.Fatal("the runbook has no such section")
	}
	page, _, _ = strings.Cut(page, "\n## ")
	said = strings.ReplaceAll(strings.TrimSpace(said), filepath.Dir(c.VolumeDir), "DIR")
	for _, v := range tailVariables {
		said = v.pattern.ReplaceAllString(said, v.name)
	}
	if !strings.Contains(page, said) {
		t.Errorf("not in the runbook:\n%s", said)
	}
}

// TestRepairTailCommand is the good case, word for word as the runbook has it.
func TestRepairTailCommand(t *testing.T) {
	c, config := tornVolume(t)
	_, err := openLocal(t.Context(), c)
	var torn *segment.TornTail
	if !errors.As(err, &torn) || !strings.Contains(err.Error(), "volume-repair-tail") && !strings.Contains(err.Error(), fsservice.TailRunbook) {
		t.Fatalf("start: %v", err)
	}
	_, refusal, _ := strings.Cut(err.Error(), ": ")
	inRunbook(t, c, refusal)
	segmentName, before := openSegment(t, c)
	plan, err := repairTailCLI(t, config, "")
	if err != nil {
		t.Fatal(err)
	}
	inRunbook(t, c, plan)
	if _, now := openSegment(t, c); !bytes.Equal(now, before) {
		t.Fatal("the dry run changed the journal")
	}
	if _, err = os.Stat(filepath.Join(c.VolumeDir, "source", "torn-evidence")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("the dry run left something: %v", err)
	}
	done, err := repairTailCLI(t, config, planDigest(t, plan))
	if err != nil {
		t.Fatal(err)
	}
	inRunbook(t, c, done)
	if _, now := openSegment(t, c); !bytes.Equal(now, before[:torn.Boundary]) {
		t.Fatalf("%s has %d bytes", segmentName, len(now))
	}
	again, err := repairTailCLI(t, config, "")
	if err != nil {
		t.Fatal(err)
	}
	inRunbook(t, c, again)
	requireTailFiles(t, c, 3)
}

// TestRepairTailCommandRefuses: C1, C2 and C7 as only the command can meet
// them, and the wording of C5 and C10.
func TestRepairTailCommandRefuses(t *testing.T) {
	c, config := tornVolume(t)
	name, before := openSegment(t, c)
	plan, err := repairTailCLI(t, config, "")
	if err != nil {
		t.Fatal(err)
	}
	digest := planDigest(t, plan)
	refused := func(condition int, confirm string) {
		t.Helper()
		_, err := repairTailCLI(t, config, confirm)
		var r *fsservice.TailRefused
		if !errors.As(err, &r) || r.Condition != condition {
			t.Fatalf("got %v, want C%d", err, condition)
		}
		inRunbook(t, c, err.Error())
		if _, now := openSegment(t, c); condition != 5 && !bytes.Equal(now, before) {
			t.Fatal("the journal changed")
		}
	}
	lock, err := flockVolume(c)
	if err != nil {
		t.Fatal(err)
	}
	refused(1, digest)
	if err = lock.Close(); err != nil {
		t.Fatal(err)
	}
	refused(10, strings.Repeat("0", 64))
	pointer := filepath.Join(c.VolumeDir, "workspaces", "REUSE")
	if err = os.WriteFile(pointer, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	refused(7, digest)
	if err = os.Remove(pointer); err != nil {
		t.Fatal(err)
	}
	reg, ctl := failpoint.NewForTesting()
	if _, err = ctl.Enable(failpoint.RepairEvidenceWritten, failpoint.Rule{Action: failpoint.ReturnError, Err: errors.New("no space left on device")}); err != nil {
		t.Fatal(err)
	}
	repairFailpoints = reg
	defer func() { repairFailpoints = nil }()
	refused(10, digest)
	// Other evidence at the last moment, so that the cut itself is refused.
	reg, ctl = failpoint.NewForTesting()
	a, err := ctl.Enable(failpoint.RepairEvidenceSynced, failpoint.Rule{Action: failpoint.Block, Nth: 1})
	if err != nil {
		t.Fatal(err)
	}
	repairFailpoints = reg
	go func() {
		<-a.Triggered()
		defer a.Release()
		kept, err := filepath.Glob(filepath.Join(c.VolumeDir, "source", "torn-evidence", "*", "*", "*", "*", "owner", "*.partial"))
		if err != nil || len(kept) != 1 || os.WriteFile(kept[0], []byte("x"), 0o600) != nil {
			t.Error(kept, err)
		}
	}()
	refused(10, digest)
	if err = os.WriteFile(name, before[:bytes.LastIndex(before, []byte("HFSJREC\x00"))], 0o600); err != nil {
		t.Fatal(err)
	}
	appendTo(t, name, bytes.Repeat([]byte{0xff}, 100))
	refused(5, "")
}

// TestRepairTailReplication (C2): refused before the volume is read.
func TestRepairTailReplication(t *testing.T) {
	c, config := tornVolume(t)
	c.AllOrigin = true
	err := runRepairTail(t.Context(), c, config, "", &bytes.Buffer{}, &bytes.Buffer{})
	var r *fsservice.TailRefused
	if !errors.As(err, &r) || r.Condition != 2 {
		t.Fatalf("got %v", err)
	}
	inRunbook(t, c, err.Error())
}

func TestRepairTailNFSLimits(t *testing.T) {
	c, config := tornVolume(t)
	c.NFSListen, c.NFSClient, c.NFSLogicalBytes = "10.9.9.1:12049", "10.9.9.2", 64<<20
	var out bytes.Buffer
	if err := runRepairTail(t.Context(), c, config, "", &out, &bytes.Buffer{}); err != nil {
		t.Fatal(err)
	}
	if err := runRepairTail(t.Context(), c, config, planDigest(t, out.String()), &out, &bytes.Buffer{}); err != nil {
		t.Fatal(err)
	}
	requireTailFiles(t, c, 3)
}

func TestRepairTailFlags(t *testing.T) {
	_, config := fixtureConfig(t)
	for _, args := range [][]string{
		{"volume-repair-tail", "--config", config},
		{"volume-repair-tail", "--disposable-validation"},
		{"volume-repair-tail", "--config", config, "--disposable-validation", "--self-client"},
		{"volume-init", "--config", config, "--disposable-validation", "--confirm", "x"},
		{"volume-repair-tail", "--config", config, "--disposable-validation"}, // no volume there
	} {
		if err := Run(t.Context(), args, &bytes.Buffer{}, &bytes.Buffer{}); err == nil {
			t.Errorf("accepted %v", args)
		}
	}
}
