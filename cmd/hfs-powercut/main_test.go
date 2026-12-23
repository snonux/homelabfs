package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/powercut"
)

// mainEnv makes this test binary the tool itself: only a process can be told to
// end.
const mainEnv = "HFS_POWERCUT_MAIN"

func TestMain(m *testing.M) {
	if os.Getenv(mainEnv) == "1" {
		main()
		os.Exit(0)
	}
	os.Exit(m.Run())
}

// TestRecordToldToEnd is T1 of review round 3: the driver ends the recorder with
// SIGTERM when a cut hit nothing. What the writer said until then, here a refused
// start, must be in acks.json, which is all that the judge reads.
func TestRecordToldToEnd(t *testing.T) {
	dir := t.TempDir()
	plan := filepath.Join(dir, "round.json")
	if err := powercut.WriteJSON(plan, powercut.PlanRound("x", "/x", 2, 500, powercut.Options{})); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(os.Args[0], "record", "-round", plan, "-out", dir, "--",
		"/bin/sh", "-c", "echo 'N start index.db: checksum mismatch'; exec sleep 60")
	cmd.Env = append(os.Environ(), mainEnv+"=1")
	var out strings.Builder
	cmd.Stdout, cmd.Stderr = &out, &out
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	for end := time.Now().Add(20 * time.Second); ; time.Sleep(10 * time.Millisecond) {
		raw, _ := os.ReadFile(filepath.Join(dir, "acks.log"))
		if strings.Contains(string(raw), "checksum mismatch\n") {
			break
		}
		if time.Now().After(end) {
			_ = cmd.Process.Kill()
			t.Fatalf("the recorder logged nothing: %s", out.String())
		}
	}
	// The line is logged before it is acted on.
	time.Sleep(200 * time.Millisecond)
	if err := cmd.Process.Signal(syscall.SIGTERM); err != nil {
		t.Fatal(err)
	}
	if err := cmd.Wait(); err != nil {
		t.Errorf("%v: %s", err, out.String())
	}
	var a powercut.Acks
	if err := powercut.ReadJSON(filepath.Join(dir, "acks.json"), &a); err != nil {
		t.Fatal(err)
	}
	if a.Missed["start"].Error != "index.db: checksum mismatch" || a.Ended != "the recorder was stopped" || a.CutAsked {
		t.Errorf("%+v", a)
	}
}
