//go:build linux || freebsd

package daemoncli

import (
	"bufio"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

const replacedEnv = "HOMELABFS_TEST_REPLACED"

// TestSuperviseReplacedProgram: a package replaces the program below a running supervisor (task
// tr3). SIGHUP must then start what is installed under the same name. Only FreeBSD forgets the
// name of an unlinked program, so on Linux this passed before too; run it there as well.
// tools/cloud/package-vm.sh does the same with the package.
func TestSuperviseReplacedProgram(t *testing.T) {
	if os.Getenv(replacedEnv) != "" {
		_, _ = ownProgram() // as runNFSSupervise does first
		fmt.Println("started")
		_, _ = bufio.NewReader(os.Stdin).ReadString('\n')
		cmd, err := superviseChild("config")
		if err != nil {
			t.Fatal(err)
		}
		fmt.Println("child", cmd.Path)
		return
	}
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	name := filepath.Join(dir, "homelabfs")
	copyProgram(t, name)
	cmd := exec.CommandContext(t.Context(), name, "-test.run=^TestSuperviseReplacedProgram$")
	cmd.Env = append(os.Environ(), replacedEnv+"=1")
	in, err := cmd.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	out, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	lines := bufio.NewReader(out)
	if line, err := lines.ReadString('\n'); err != nil || line != "started\n" {
		t.Fatalf("%q, %v", line, err)
	}
	// As pkg does: a new file under another name, then a rename over the old one.
	copyProgram(t, name+".next")
	if err := os.Rename(name+".next", name); err != nil {
		t.Fatal(err)
	}
	if _, err := io.WriteString(in, "\n"); err != nil {
		t.Fatal(err)
	}
	rest, _ := io.ReadAll(lines)
	if err := cmd.Wait(); err != nil || !strings.Contains(string(rest), "child "+name+"\n") {
		t.Fatalf("%v: %s", err, rest)
	}
}

func copyProgram(t *testing.T, name string) {
	t.Helper()
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	from, err := os.Open(self)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = from.Close() }()
	to, err := os.OpenFile(name, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o700)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := io.Copy(to, from); err != nil {
		t.Fatal(err)
	}
	if err := to.Close(); err != nil {
		t.Fatal(err)
	}
}
