//go:build linux

package daemoncli

import (
	"io"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/recovery"
)

const firstChild = "HOMELABFS_TAKEOVER_FIRST_CONFIG"

// TestTakeoverFirstHelper is the daemon that TestTakeoverFirstKilled kills.
func TestTakeoverFirstHelper(t *testing.T) {
	file := os.Getenv(firstChild)
	if file == "" {
		t.Skip("only a helper")
	}
	c, err := loadConfig(t.Context(), file)
	if err != nil {
		t.Fatal(err)
	}
	o := anyTakeover()
	o.formationDir = os.Getenv(firstChild + "_DIR")
	serve, err := startReplicationServe(t.Context(), c, slog.New(slog.NewTextHandler(io.Discard, nil)), o)
	if err != nil {
		t.Fatal(err)
	}
	t.Fatal(serve.run(t.Context())) // the parent kills this process
}

func startTakeoverFirstChild(t *testing.T, c Config, dir string) *exec.Cmd {
	t.Helper()
	bin, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.CommandContext(t.Context(), bin, "-test.run=^TestTakeoverFirstHelper$")
	cmd.Env = append(os.Environ(), firstChild+"="+configName(c), firstChild+"_DIR="+dir)
	cmd.Stdout, cmd.Stderr = os.Stderr, os.Stderr
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = cmd.Process.Kill(); _ = cmd.Wait() })
	for end := time.Now().Add(30 * time.Second); !present(filepath.Join(c.ControlDir, serveAdminSocket)); time.Sleep(10 * time.Millisecond) {
		if time.Now().After(end) {
			t.Fatal("the daemon in a process of its own does not come")
		}
	}
	return cmd
}

// complete is a record that its writer has ended.
func complete(name string) bool {
	raw, err := os.ReadFile(name)
	return err == nil && len(raw) > 0
}

// carries copies the records of kind that are there from each formation directory to the others.
func (x *takeoverFirst) carries(kind string, nodes ...int) {
	x.t.Helper()
	for _, m := range nodes {
		name := x.configs[m].NodeID + "." + kind + ".json"
		from := filepath.Join(x.dirs[m], name)
		x.await("the "+kind+" of daemon "+itoa(m), func() bool { raw, _ := os.ReadFile(from); return strings.HasSuffix(string(raw), "\n") })
		raw, err := os.ReadFile(from)
		if err != nil {
			x.t.Fatal(err)
		}
		for to := range x.dirs {
			if to == m {
				continue
			}
			part := filepath.Join(x.dirs[to], "part")
			if err := os.WriteFile(part, raw, 0o600); err != nil {
				x.t.Fatal(err)
			}
			if err := os.Rename(part, filepath.Join(x.dirs[to], name)); err != nil {
				x.t.Fatal(err)
			}
		}
	}
}

// kill ends the daemon in its own process as a crash does. The next start would remove its socket by itself; it goes
// here, since who starts the next one waits for the socket to appear.
func (x *takeoverFirst) kill() {
	x.t.Helper()
	if err := x.child.Process.Kill(); err != nil {
		x.t.Fatal(err)
	}
	_ = x.child.Wait()
	if err := os.Remove(filepath.Join(x.configs[x.other].ControlDir, serveAdminSocket)); err != nil {
		x.t.Fatal(err)
	}
}

// A or C is killed behind each record that it writes. It never tells SERVING again, with the directory it is refused, and
// before its last record nobody else serves without it, also if all that is there is carried on.
func TestTakeoverFirstKilled(t *testing.T) {
	for _, victim := range []int{0, 2} {
		for _, record := range []string{"attestation", "prepared", "receipt", "committed"} {
			t.Run(itoa(victim)+" behind "+record, func(t *testing.T) { killedBehind(t, victim, record) })
		}
	}
}

func killedBehind(t *testing.T, victim int, last string) {
	x := newTakeoverFirstBut(t, victim, func(int, *Config, *serveOptions) {})
	x.build()
	x.registers()
	installFirst(t, x.serveCluster, x.dst)
	own := func(kind string) string {
		return filepath.Join(x.dirs[victim], x.configs[victim].NodeID+"."+kind+".json")
	}
	x.await("the attestation", func() bool { return complete(own("attestation")) })
	others := []int{1, 2 - victim}
	switch last {
	case "attestation":
		x.kill()
		x.carries("attestation", 0, 1, 2)
		x.carries("receipt", others...)
	case "prepared", "receipt":
		x.carries("attestation", 0, 1, 2)
		x.await("the receipt", func() bool { return complete(own("receipt")) })
		x.kill()
		if last == "prepared" { // killed just before it wrote its receipt
			if err := os.Remove(own("receipt")); err != nil {
				t.Fatal(err)
			}
			x.carries("receipt", others...)
		} else {
			x.carries("receipt", 0, 1, 2)
		}
	case "committed":
		x.carries("attestation", 0, 1, 2)
		x.carries("receipt", 0, 1, 2)
		committed := filepath.Join(x.configs[victim].ControlDir, "formation-v1", uuidN(1).String(), "committed.json")
		x.await("the last record", func() bool { return complete(committed) })
		x.kill()
	}
	time.Sleep(300 * time.Millisecond)
	for _, m := range others {
		if x.says(m).Formed && last != "committed" {
			t.Fatalf("daemon %d serves without the killed one", m)
		}
	}
	x.comesBack(victim)
}

// comesBack starts the killed daemon again, in this process: with the directory it is refused, and without it it is no member.
func (x *takeoverFirst) comesBack(m int) {
	x.t.Helper()
	c, err := loadConfig(x.t.Context(), configName(x.configs[m]))
	if err != nil {
		x.t.Fatal(err)
	}
	o := anyTakeover()
	quiet := slog.New(slog.NewTextHandler(io.Discard, nil))
	for _, dir := range []string{x.dirs[m], freshFormationDir(x.t)} {
		o.formationDir = dir
		if s, err := startReplicationServe(x.t.Context(), c, quiet, o); err == nil || s != nil {
			x.t.Fatalf("a second launch forms with %s: %v", dir, err)
		}
	}
	o.formationDir = ""
	x.startOne(m, o)
	time.Sleep(200 * time.Millisecond)
	if st, known := x.serves[m].node.Readiness().Status(x.auth().Closure); known && st.Phase == recovery.Serving || x.serves[m].node.Replication().Ready() == nil {
		x.t.Fatalf("the killed daemon tells SERVING again: %+v", st)
	}
}
