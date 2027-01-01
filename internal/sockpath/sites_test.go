package sockpath

import (
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"syscall"
	"testing"
)

// sites are the files of this repository, tests apart, with a line that names
// a unix socket: its network, a call that binds or dials one, or a file name
// that ends in .sock. Each has the number of such lines and what keeps its
// path under the limit. A new line fails TestEverySocketSiteIsKnown: check its
// path with Check where the path is first known (for a socket in control_dir,
// add it to configSockets in internal/daemoncli/config.go; a command that binds
// or dials it loads its configuration with withSockets), then list it here.
var sites = map[string]struct {
	lines int
	how   string
}{
	"internal/admin/server.go":                             {1, "Listen: Check before the bind; every admin socket of the daemon and of the lab supervisors is bound here"},
	"internal/admin/stale.go":                              {1, "dials what it found at a path that Listen binds, to remove a dead one; any failure but ECONNREFUSED keeps it"},
	"internal/admin/loss_serve.go":                         {1, "dialPrivate: Check before the dial; every Call* dials here"},
	"internal/admin/entrance.go":                           {4, "openEntrance and dialRecovery: Check before the bind and before the dial"},
	"internal/daemoncli/admin.go":                          {1, "admin-VOLUME.sock in control_dir: configSockets, checked by every command that binds or dials (withSockets)"},
	"internal/daemoncli/w1keys.go":                         {1, "replication-admin.sock in control_dir: configSockets"},
	"internal/daemoncli/journal_control.go":                {1, "reads names in control_dir, binds and dials nothing"},
	"internal/daemoncli/version_gate_takeover.go":          {1, "knows the names of dead sockets in control_dir, binds and dials nothing"},
	"internal/csicommand/config.go":                        {2, "--endpoint: Check in parseEndpoint"},
	"internal/csicommand/service.go":                       {1, "binds the parsed --endpoint"},
	"internal/csicommand/launch.go":                        {1, "an argument for kubelet's registrar, which binds it"},
	"internal/powercut/daemon.go":                          {2, "dials sockets found in a control directory to remove a dead one; any failure but ECONNREFUSED keeps it"},
	"internal/labrunner/canary/site.go":                    {1, "the length is checked with the site; scripts on a node ask there by nc"},
	"internal/labrunner/fault.go":                          {1, "plan validation of a name, binds and dials nothing"},
	"internal/labrunner/fault_binding.go":                  {1, "admin.Call"},
	"internal/labrunner/fault_native.go":                   {1, "admin.Listen and admin.Call"},
	"internal/labrunner/fault_supervisor.go":               {1, "admin.Listen"},
	"internal/labrunner/private_etcd_collect.go":           {1, "admin.Call"},
	"internal/labrunner/private_etcd_native.go":            {1, "admin.Call"},
	"internal/nativesuite/layout.go":                       {2, "names only: Check in StartDaemon and Start"},
	"internal/nativesuite/daemon.go":                       {1, "StartDaemon: Check first"},
	"internal/nativesuite/supervise.go":                    {2, "Start: Check before the supervisor binds; ask dials what was bound"},
	"internal/recovery/exclusion/fencehost/guest_linux.go": {2, "the monitor of a local test VM, which QEMU binds beside the VM's disk and tell dials; with a path too long QEMU does not start"},
	"internal/smokeadapter/formation.go":                   {1, "a name that a script on the lab host waits for, binds and dials nothing"},
	"tools/lab/canary-pair-vm.sh":                          {1, "dials the monitor of a local VM, which QEMU binds beside the VM's disk; with a path too long QEMU does not start"},
}

var (
	goSite     = regexp.MustCompile(`"unix(gram|packet)?"|ListenUnix|DialUnix|unix://|AF_UNIX|\.sock"|\.sock\b`)
	scriptSite = regexp.MustCompile(`AF_UNIX|UNIX-(LISTEN|CONNECT)|\bnc +-[a-zA-Z]*U`)
)

// siteLines counts, per file below root, the lines that name a unix socket.
func siteLines(t *testing.T, root string) map[string]int {
	t.Helper()
	found := map[string]int{}
	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(root, path)
		if err != nil {
			return err
		}
		base := d.Name()
		if d.IsDir() {
			if base == ".git" || rel == "evidence" || rel == "docs" || rel == "internal/sockpath" {
				return filepath.SkipDir
			}
			return nil
		}
		var re *regexp.Regexp
		switch {
		case strings.HasSuffix(base, "_test.go") || strings.HasPrefix(base, "test_") || strings.HasSuffix(base, "_test.py"):
			return nil
		case strings.HasSuffix(base, ".go"):
			re = goSite
		case strings.HasSuffix(base, ".sh") || strings.HasSuffix(base, ".py"):
			re = scriptSite
		default:
			return nil
		}
		raw, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		for line := range strings.Lines(string(raw)) {
			if code, _, _ := strings.Cut(line, "//"); re.MatchString(code) || re == goSite && strings.Contains(line, "unix://") {
				found[filepath.ToSlash(rel)]++
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return found
}

// Every place that makes or dials a unix socket is known, so that its path is
// checked: a new one, or one more line in a known file, fails here.
func TestEverySocketSiteIsKnown(t *testing.T) {
	found := siteLines(t, filepath.Join("..", ".."))
	for file, n := range found {
		if want, ok := sites[file]; !ok || want.lines != n {
			t.Errorf("%s: %d lines name a unix socket, %d are known: see the comment of sites", file, n, want.lines)
		}
	}
	for file, want := range sites {
		if want.how == "" || found[file] == 0 {
			t.Errorf("%s: listed with %d lines and %q, found %d", file, want.lines, want.how, found[file])
		}
	}
}

// The scan sees what it must: a planted line of each kind, and no comment.
func TestSiteScanFindsEachKind(t *testing.T) {
	root := t.TempDir()
	for name, text := range map[string]string{
		"a/listen.go":  "l, _ := net.Listen(\"unix\", p)\n",
		"a/addr.go":    "net.ListenUnix(n, a)\n// \"unix\" in a comment\n",
		"a/name.go":    "const s = \"x.sock\"\n",
		"a/url.go":     "e := \"unix://\" + p\n",
		"a/gram.go":    "net.Dial(\"unixgram\", p)\n",
		"b/tool.py":    "s = socket.socket(socket.AF_UNIX)\n",
		"b/tool.sh":    "socat - UNIX-CONNECT:/x\n",
		"a/tcp.go":     "net.Listen(\"tcp\", a)\n",
		"a/x_test.go":  "net.Listen(\"unix\", p)\n",
		"b/test_x.py":  "socket.AF_UNIX\n",
		"docs/note.go": "net.Listen(\"unix\", p)\n",
	} {
		path := filepath.Join(root, name)
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			t.Fatal(err)
		}
		syscall.ForkLock.RLock() // some are scripts: no child may inherit one open for writing
		err := os.WriteFile(path, []byte(text), 0o600)
		syscall.ForkLock.RUnlock()
		if err != nil {
			t.Fatal(err)
		}
	}
	found := siteLines(t, root)
	for _, name := range []string{"a/listen.go", "a/addr.go", "a/name.go", "a/url.go", "a/gram.go", "b/tool.py", "b/tool.sh"} {
		if found[name] != 1 {
			t.Errorf("%s: %d lines found, want 1", name, found[name])
		}
	}
	if len(found) != 7 {
		t.Errorf("found %v, want 7 files", found)
	}
}
