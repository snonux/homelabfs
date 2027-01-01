package launchguard

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"syscall"
	"testing"

	"git.buetow.org/homelabfs/internal/fencebroker/codec"
)

const root = "../../.."

// kind says why a launch of the inventory may stand where it is.
type kind int

const (
	viaSwitch kind = iota // the line inside guardBlock: guarded once the switch is on
	theGuard              // the guard's own start
	otherVM               // starts a VM that is no fence target: by its literal name, or on this exact line
	aClient               // reboots an NFS client from inside: no fence target, and the script refuses lab hosts
	cloudVM               // starts a throwaway VM by tools/cloud/vm.sh, which knows no lab host and reaches none
	onlyText              // prints or matches the words
	proof                 // a person types it once to see it fail
	open                  // starts an enrolled guest without the guard, until its configuration on f3 is closed
)

// inventory is every launch path in the repository: the file, the exact line
// and its kind. A launch that is not here fails TestEveryLaunchPathIsKnown, and
// so does an entry that is gone. docs/spec/Fence-store.md, "Launch paths", has
// the same list and what lies outside the repository.
var inventory = map[string]kind{
	`tools/lab/vms.sh: off) vm start "$1" ;;`:                                          viaSwitch, // start-lab, start-guest0
	`tools/lab/guest-vm-host.sh: off) vm start "$1" ;;`:                                viaSwitch, // start-lab: hfs-test1
	`internal/fencebroker/sshexec/launch.go: cmd := exec.Command(h.vm, "start", name)`: theGuard,
	`tools/lab/vms.sh: if stopped rocky; then vm start rocky; fi`:                      otherVM,
	// QEMU VMs n0, n1, n2 and r0 of tools/cloud/vm.sh, on the machine the script runs on: not vm-bhyve, not the lab.
	`tools/cloud/transactions.sh: $VM start r0 7>&-`: otherVM,
	`tools/cloud/transactions.sh: [ -e "${HFS_VMS:-$HOME/hfs-vms}/$n/seeded" ] || { $VM start "$n" 7>&- && $VM stop "$n"; }`: otherVM,
	`tools/cloud/three-nodes.sh: grep -q "^$v port" <<<"$running" || { $VM start "$v" 7>&- & pids+=($!); }`:                  otherVM,
	`tools/cloud/canary.sh: $VM start r0 7>&-`:                                                             otherVM,
	`tools/cloud/canary.sh: [ -e "$vms/$name/seeded" ] || { $VM start "$name" 7>&- && $VM stop "$name"; }`: otherVM,
	`tools/cloud/takeover.sh: MEM=1536 $VM start r0 7>&-`:                                                  otherVM,
	// The first start of a VM that was just made, before the fence host of the test knows it.
	`tools/cloud/takeover.sh: [ -e "${HFS_VMS:-$HOME/hfs-vms}/$n/seeded" ] || { $VM start "$n" 7>&- && $VM stop "$n"; }`:                        otherVM,
	`tools/cloud/rows.sh: [ -e "${HFS_VMS:-$HOME/hfs-vms}/$n/seeded" ] || { $VM start "$n" 7>&- && $VM stop "$n"; }`:                            otherVM,
	`tools/cloud/suite-vms.sh: grep -q "^n$n port" <<<"$running" || { "$VM" start "n$n" 7>&- & pids+=($!); }`:                                   otherVM,
	`tools/lab/vms.sh: echo 'would run: vm start hfs-test0'`:                                                                                    onlyText,
	`tools/lab/guest-vm-host.sh: if [ "$APPLY" = 0 ]; then echo '+ admission as in vms.sh start-guest0, then vm start hfs-test1'; return 0; fi`: onlyText,
	`tools/lab/fence-host.sh: others=$(printf '%s\n' "$others" | grep -Ev '^([0-9]+ (bhyve: rocky \(bhyve\)|.*/vm _run rocky *))?$' || true)`:   onlyText,
	`tools/lab/power-cut-host.sh: known=$(bhyve -s help) || refuse 'bhyve -s help failed'`:                                                      onlyText,
	// The rehearsal on a local pair of VMs: the list of what it plays, and its stand-in for "ssh f3", which refuses these words.
	"tools/lab/canary_rehearse.py: ('f3', '`vm list`, `vm switch list`, `vm stop rocky`, `vm start rocky`', 'a request in a file; the workstation switches the Rocky VM off and on'),": onlyText,
	`tools/lab/canary_rehearse.py: if host == 'f3' and re.search(r'\b(vm|zrepl|swapinfo|bhyvectl|shutdown|reboot)\b(?! *=)', re.sub(r'/\S+', '', cmd)):`:                               onlyText,
	// Step M8 of mc5: Rocky, in a VM on the laptop, restarts while nobody serves its mount.
	`tools/lab/restart-pair-rocky.py: done = subprocess.run(['systemd-run', '--on-active=2', '--timer-property=AccuracySec=100ms', 'systemctl', 'reboot'], capture_output=True, text=True)`: aClient,
	// Task cl5: a FreeBSD VM under QEMU outside the lab, whose disk writes are recorded.
	`tools/lab/cl5_cuts.py: started = vm("start", name, env={**os.environ, "HFS_VM_ARGS": extra})`: cloudVM,
	// Task tr3: a throwaway VM of vm.sh restarts, and gets a stand-in for the rc script vm that starts nothing.
	`tools/cloud/package-vm.sh: bsd 'shutdown -r now' >/dev/null 2>&1 || true`:                                cloudVM,
	`tools/cloud/package-vm.sh: put "$F" /usr/local/etc/rc.d/vm 0555 <<-S`:                                    onlyText,
	`tools/cloud/package-vm.sh: yes "before the service vm" "[ \"\$(cat /var/log/vm-start.log)\" = served ]"`: onlyText,
	// The person's proof that a typed start ends without a guest.
	"docs/lab/Fence-store.md: vm start hfs-test0": proof,
	// A reboot from inside: vm-bhyve starts bhyve again by itself, until the
	// guest's configuration on f3 is closed. The case then starts it by vms.sh.
	`tools/lab/guest-vm-window.sh: watched "$end" guest_ssh 'shutdown -r now' || return 1`: open,
}

// guardBlock stands, byte for byte, in every script that starts a guest.
var guardBlock = regexp.MustCompile(`(?m)^launch_guard=(\w*)
start_guest\(\) \{
case \$launch_guard in
off\) vm start "\$1" ;;
on\) /var/db/homelabfs-fence/bin/hfs-fence launch -store /var/db/homelabfs-fence -copy /var/db/homelabfs-fence-copy -name "\$1" ;;
\*\) echo "launch guard: \$launch_guard" >&2; exit 1 ;;
esac
\}$`)

const sep = `["'` + "`" + `,\s\[\](){}]+` // between two words of a command, in sh, Go or Python

// startVerbs are vm-bhyve's words that start a guest. It takes every clear
// abbreviation: "vm rest NAME" is vm restart.
const startVerbs = `(?:start(?:a|al|all)?|rest(?:a|ar|art)?|reset?|_r(?:u|un)?|ins(?:t|ta|tal|tall)?)`

// launches are the ways to start a VM: vm-bhyve, its autostart, bhyve itself,
// and a reboot from inside a guest.
var launches = regexp.MustCompile(strings.Join([]string{
	`(?i:\bvm(?:cmd|command|_?bin)?)\b["'}]*` + sep + `(?:-\w+` + sep + `)*` + startVerbs + `\b`,
	`\bvm_(?:list|enable)["']?\+?=`, `\brc\.d/vm\b`, `\bservice` + sep + `vm\b`,
	`\bbhyve(?:load)?["',\s]+-\w`, `\bgrub-bhyve\b`, `\bbhyvectl\b`,
	`\bshutdown` + sep + `-\w*r`, `\bsystemctl` + sep + `(?:-\S+` + sep + `)*(?:reboot|kexec)`, `\binit` + sep + `6\b`, `(?i:ssh)\b.*\breboot\b`,
}, "|"))

// inDocs are launches that a runbook must not tell a person to type.
var inDocs = regexp.MustCompile(`\bvm\s+(?:-\w+\s+)*(?:starta(?:l|ll)?\b|` + startVerbs + `\s+\S*hfs-test)`)

// skipped holds no live launch path: tests and their fakes, and frozen records. Nor
// do two things that are in a checkout but not in the repository: what Python compiled
// from sources that are scanned themselves, and other worktrees.
var skipped = regexp.MustCompile(`(^|/)(\.git|testdata|__pycache__)(/|$)|^\.claude/worktrees(/|$)|_test\.go$|(^|/)test_[^/]*\.py$|^(evidence|docs/status-log|docs/reviews|docs/lab/results)(/|$)`)

// scan returns each line below dir that can start a VM, as "file: line", with
// its count. Comment lines do not count, except in documents.
func scan(t *testing.T, dir string) (found map[string]int, files int) {
	t.Helper()
	found = map[string]int{}
	err := filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		name, err := filepath.Rel(dir, p)
		if err != nil {
			return err
		}
		if skipped.MatchString(name) {
			if d.IsDir() {
				return fs.SkipDir
			}
			return nil
		}
		if !d.Type().IsRegular() {
			return nil
		}
		b, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		files++
		doc := strings.HasSuffix(name, ".md")
		for line := range strings.SplitSeq(strings.ReplaceAll(string(b), "\\\n", " "), "\n") {
			line = strings.TrimSpace(line)
			if doc && inDocs.MatchString(line) || !doc && launches.MatchString(line) && !strings.HasPrefix(line, "#") && !strings.HasPrefix(line, "//") {
				found[name+": "+line]++
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return found, files
}

func TestEveryLaunchPathIsKnown(t *testing.T) {
	found, files := scan(t, root)
	if files < 1000 {
		t.Fatalf("only %d files scanned", files)
	}
	for _, line := range slices.Sorted(maps.Keys(found)) {
		k, known := inventory[line]
		switch {
		case !known:
			t.Errorf("a launch outside the guard, or a new one that inventory does not have:\n%s", line)
		case found[line] != 1:
			t.Errorf("%d times:\n%s", found[line], line)
		case !validLaunchKind(line, k):
			t.Errorf("wrong inventory classification:\n%s", line)
		}
	}
	for _, line := range slices.Sorted(maps.Keys(inventory)) {
		if found[line] == 0 {
			t.Errorf("gone, drop it here and in the spec:\n%s", line)
		}
	}
}

// guardIsOn says what the scripts and the helper have to say. It, the switches and
// GUARD change in one commit (slice 5c), merged only once f3 is changed: no path of
// the inventory is open then.
const guardIsOn = false

// guardDigest is what GUARD must be once the guard is on: SHA-256 over the guard's
// own sources and the lines that call it (docs/spec/Fence-store.md, "Launch guard").
func guardDigest(t *testing.T) string {
	t.Helper()
	files, err := filepath.Glob(filepath.Join(root, "internal/fencebroker/launchguard/*.go"))
	must(t, err)
	says, err := filepath.Glob(filepath.Join(root, "internal/fencebroker/handin/*.go")) // what the permit tells the guest
	must(t, err)
	files = append(append(files, says...), filepath.Join(root, "internal/fencebroker/sshexec/launch.go"))
	h := sha256.New()
	n := 0
	for _, p := range files {
		if strings.HasSuffix(p, "_test.go") {
			continue
		}
		b, err := os.ReadFile(p)
		must(t, err)
		name, err := filepath.Rel(root, p)
		must(t, err)
		_, _ = fmt.Fprintf(h, "%s %d\n%s", name, len(b), b)
		n++
	}
	if n != 14 {
		t.Fatalf("%d sources of the guard", n)
	}
	b, err := os.ReadFile(filepath.Join(root, "tools/lab/vms.sh"))
	must(t, err)
	m := guardBlock.FindSubmatch(b)
	if m == nil {
		t.Fatal("no guard block")
	}
	_, lines, _ := strings.Cut(string(m[0]), "\n") // without the switch itself
	_, _ = fmt.Fprintf(h, "start_guest %d\n%s", len(lines), lines)
	return hex.EncodeToString(h.Sum(nil))
}

// Every script that starts a guest has the same block and calls it. The switch and
// the helper's GUARD are what guardIsOn says, everywhere, never one without the
// other.
func TestTheSwitchIsEverywhereTheSame(t *testing.T) {
	guard, state, digest := "none", "off", guardDigest(t)
	if guardIsOn {
		guard, state = digest, "on"
	}
	helper, err := os.ReadFile(filepath.Join(root, "internal/fencebroker/sshexec/hfs-fence-host.sh"))
	must(t, err)
	if strings.Count(string(helper), "\nGUARD=") != 1 || !strings.Contains(string(helper), "\nGUARD="+guard+"\n") {
		t.Errorf("the helper must have GUARD=%s (with the guard on, its digest is %s)", guard, digest)
	}
	scripts := 0
	for line, k := range inventory {
		if k == open && guardIsOn {
			t.Errorf("the guard is on and this path is open: %s", line)
		}
		if k != viaSwitch {
			continue
		}
		scripts++
		name, _, _ := strings.Cut(line, ": ")
		b, err := os.ReadFile(filepath.Join(root, name))
		must(t, err)
		m := guardBlock.FindAllStringSubmatch(string(b), -1)
		if len(m) != 1 || strings.Count(string(b), "launch_guard=") != 1 {
			t.Errorf("%s: %d guard blocks, want exactly one", name, len(m))
			continue
		}
		if m[0][1] != state {
			t.Errorf("%s: the launch guard is %q, want %q", name, m[0][1], state)
		}
		if n := strings.Count(string(b), "start_guest "); n == 0 {
			t.Errorf("%s: start_guest is never called", name)
		}
	}
	if scripts != 2 {
		t.Errorf("%d scripts start guests", scripts)
	}
}

// The guard, the helper and the runbook mean the same store and permit file.
func TestThePermitIsOneFile(t *testing.T) {
	for name, want := range map[string]string{
		"internal/fencebroker/sshexec/hfs-fence-host.sh": "\nROOT=" + InstalledStore + "\n",
		"docs/lab/Fence-store.md":                        `on_restart="shutdown" bhyve_options="-k ` + Guard{Store: InstalledStore}.permitPath("$g") + `"`,
	} {
		b, err := os.ReadFile(filepath.Join(root, name))
		must(t, err)
		if !strings.Contains(string(b), want) {
			t.Errorf("%s has no %q", name, want)
		}
	}
}

// Step 3 of the runbook, as it stands there: twice in a row, or after a stop half
// way, it keeps the first backup and ends with the closed files.
func TestTheRunbooksStepKeepsTheFirstBackup(t *testing.T) {
	b, err := os.ReadFile(filepath.Join(root, "docs/lab/Fence-store.md"))
	must(t, err)
	_, script, _ := strings.Cut(string(b), "   (set -eu\n   cd /zroot/bhyve/homelabfs-lab\n")
	script, _, ok := strings.Cut(script, ")\n   ```\n")
	if !ok {
		t.Fatal("no script in the runbook")
	}
	dir := t.TempDir()
	// sysrc -f FILE NAME=VALUE...: replaces a line or appends one.
	writeProgram(t, filepath.Join(dir, "sysrc"), `#!/bin/sh
[ ! -e fail ] || exit 1
f=$2; shift 2
for a; do grep -v "^${a%%=*}=" "$f" >t || :; echo "${a%%=*}=\"${a#*=}\"" >>t; cat t >"$f"; done
`)
	run := func(want bool) {
		t.Helper()
		cmd := exec.Command("/bin/sh", "-euc", script) //nolint:gosec // the runbook's own
		cmd.Dir, cmd.Env = dir, []string{"PATH=" + dir + ":/usr/bin:/bin"}
		if out, err := cmd.CombinedOutput(); (err == nil) != want {
			t.Fatalf("%v: %s", err, out)
		}
	}
	const old = "uuid=\"x\"\n"
	conf := func(g string) string { return filepath.Join(dir, g, g+".conf") }
	for _, g := range codec.EnrolledNames {
		must(t, os.Mkdir(filepath.Join(dir, g), 0o700))
		must(t, os.WriteFile(conf(g), []byte(old), 0o600))
	}
	must(t, os.WriteFile(filepath.Join(dir, "fail"), nil, 0o600))
	run(false) // stops after the first backup
	must(t, os.Remove(filepath.Join(dir, "fail")))
	for range 2 {
		run(true)
		for _, g := range codec.EnrolledNames {
			kept, err := os.ReadFile(conf(g) + ".before-guard")
			must(t, err)
			now, err := os.ReadFile(conf(g))
			must(t, err)
			if want := old + "on_restart=\"shutdown\"\nbhyve_options=\"-k " + (Guard{Store: InstalledStore}).permitPath(g) + "\"\n"; string(kept) != old || string(now) != want {
				t.Errorf("%s: backup %q, now %q", g, kept, now)
			}
		}
	}
	must(t, os.Remove(conf("hfs-test1")+".before-guard"))
	run(false) // a closed file is never taken for the old one
}

// Step 3 of the window, as it stands in the runbook: it installs both programs once
// and touches nothing that is there already.
func TestTheRunbookInstallsTheProgramsOnce(t *testing.T) {
	dir := t.TempDir()
	store := filepath.Join(dir, "store")
	must(t, os.Mkdir(store, 0o700))
	installPrograms := runbookScript(t, "```sh\n(set -eu\nr="+InstalledStore+"\n", ")\n```\n")
	replacePrograms := runbookScript(t, "   ```sh\n   (set -eu\n   b="+InstalledStore+"/bin\n", ")\n   ```\n")
	wayBack := runbookScript(t, "```sh\n(set -eu\no="+InstalledStore+"/bin\n", ")\n```\n")
	cutShort := runbookScript(t, "```sh\n(set -eu\nn="+InstalledStore+"/bin\n", ")\n```\n")
	for name, text := range map[string]string{
		// The owner needs root and FreeBSD's group; the rest is install(1).
		"install":           "#!/bin/sh\n[ \"$1 $2 $3 $4\" = '-o root -g wheel' ] || exit 64\nshift 4\nexec /usr/bin/install \"$@\"\n",
		"sha256":            "#!/bin/sh\nshift\nfor f; do sha256sum \"$f\" | cut -d' ' -f1; done\n",
		"sync":              "#!/bin/sh\n",
		"hfs-fence-host.sh": "the helper\n",
		"hfs-fence.f3":      "#!/bin/sh\necho \"$1 of the program\"\n",
	} {
		writeProgram(t, filepath.Join(dir, name), text)
	}
	call := func(script string) (string, error) {
		cmd := exec.Command("/bin/sh", "-euc", script) //nolint:gosec // the runbook's own
		cmd.Dir, cmd.Env = dir, []string{"PATH=" + dir + ":/usr/bin:/bin"}
		out, err := cmd.CombinedOutput()
		return string(out), err
	}
	run := func() (string, error) { return call("r=" + store + "\n" + installPrograms) }
	out, err := run()
	if err != nil || strings.Count(out, "\n") != 3 || !strings.HasSuffix(out, "\nhelper-sha256 of the program\n") {
		t.Fatalf("%v: %q", err, out)
	}
	for name, mode := range map[string]os.FileMode{"bin": 0o700, "launch": 0o700, "lock": 0o600, "bin/hfs-fence-host": 0o500, "bin/hfs-fence": 0o500} {
		if i, err := os.Stat(filepath.Join(store, name)); err != nil || i.Mode().Perm() != mode {
			t.Errorf("%s: %v %v", name, i, err)
		}
	}
	checkCutShort(t, dir, store, func(evidence string) (string, error) {
		return call("e=" + evidence + "\nn=" + store + "/bin\n" + cutShort)
	})
	must(t, os.WriteFile(filepath.Join(dir, "hfs-fence-host.sh"), []byte("another\n"), 0o600))
	if out, err := run(); err == nil || !strings.Contains(out, "is there: stop") {
		t.Errorf("again: %v %q", err, out)
	}
	if b, err := os.ReadFile(filepath.Join(store, "bin/hfs-fence-host")); err != nil || string(b) != "the helper\n" {
		t.Errorf("replaced: %q %v", b, err)
	}
	// "Replace the programs": the new ones stand, the old ones are kept, and a
	// second call does not write over them.
	replace := func() (string, error) { return call("b=" + store + "/bin\n" + replacePrograms) }
	if out, err := replace(); err != nil || out != "" {
		t.Fatalf("replace: %v %q", err, out)
	}
	if out, err := replace(); err == nil || !strings.Contains(out, "began already: stop") {
		t.Errorf("replace again: %v %q", err, out)
	}
	checkPrograms(t, store, "another\n")
	// The way back, from a finished replacement, once more, and from one that was cut
	// between its two mv.
	back := func() (string, error) { return call("o=" + store + "/bin\n" + wayBack) }
	for _, cut := range []bool{false, false, true} {
		if cut {
			must(t, os.Remove(filepath.Join(store, "bin/hfs-fence-host")))
			writeProgram(t, filepath.Join(store, "bin/hfs-fence-host"), "another\n")
			writeProgram(t, filepath.Join(store, "bin/hfs-fence.new"), "half")
		}
		if out, err := back(); err != nil || out != "" {
			t.Fatalf("way back: %v %q", err, out)
		}
		checkPrograms(t, store, "the helper\n")
	}
	must(t, os.Rename(filepath.Join(store, "bin/hfs-fence.old"), filepath.Join(dir, "moved")))
	if out, err := back(); err == nil || !strings.Contains(out, "is missing: stop") {
		t.Errorf("way back without the old program: %v %q", err, out)
	}
}

// checkCutShort: whatever a replacement left that stopped before its first mv is moved
// away and the installed programs stay. It touches nothing after the first mv, without
// an evidence folder or over earlier evidence.
func checkCutShort(t *testing.T, dir, store string, move func(evidence string) (string, error)) {
	t.Helper()
	left := []string{"hfs-fence-host.new", "hfs-fence.new", "hfs-fence-host.old", "hfs-fence.old"}
	count := func() int {
		names, err := filepath.Glob(filepath.Join(store, "bin/*"))
		must(t, err)
		return len(names)
	}
	for n := 1; n <= len(left); n++ {
		evidence := filepath.Join(dir, fmt.Sprintf("evidence%d", n))
		must(t, os.Mkdir(evidence, 0o700))
		for _, name := range left[:n] {
			writeProgram(t, filepath.Join(store, "bin", name), "cut")
		}
		for _, wrong := range []string{"", evidence + ".not"} {
			if out, err := move(wrong); err == nil || count() != 2+n {
				t.Errorf("evidence folder %q: %v %q", wrong, err, out)
			}
		}
		if out, err := move(evidence); err != nil || out != "" || count() != 2 {
			t.Errorf("%d files left: %v %q", n, err, out)
		}
		for _, name := range left[:n] {
			if b, err := os.ReadFile(filepath.Join(evidence, name)); err != nil || string(b) != "cut" {
				t.Errorf("%s: %q %v", name, b, err)
			}
		}
		if out, err := move(evidence); err == nil || !strings.Contains(out, "nothing began: stop") {
			t.Errorf("nothing left: %v %q", err, out)
		}
	}
	writeProgram(t, filepath.Join(store, "bin/hfs-fence-host.new"), "later")
	if out, err := move(filepath.Join(dir, "evidence1")); err == nil || !strings.Contains(out, "is there: stop") || count() != 3 {
		t.Errorf("over earlier evidence: %v %q", err, out)
	}
	must(t, os.Rename(filepath.Join(store, "bin/hfs-fence-host.new"), filepath.Join(dir, "later")))
}

// checkPrograms wants helper as the installed one, the first one kept beside it, and
// nothing half done.
func checkPrograms(t *testing.T, store, helper string) {
	t.Helper()
	names, err := filepath.Glob(filepath.Join(store, "bin/*"))
	must(t, err)
	program := "#!/bin/sh\necho \"$1 of the program\"\n"
	for name, want := range map[string]string{"hfs-fence-host": helper, "hfs-fence-host.old": "the helper\n", "hfs-fence": program, "hfs-fence.old": program} {
		b, err := os.ReadFile(filepath.Join(store, "bin", name))
		i, statErr := os.Stat(filepath.Join(store, "bin", name))
		if err != nil || statErr != nil || string(b) != want || i.Mode().Perm() != 0o500 || len(names) != 4 {
			t.Errorf("%s: %q %v %v, files %q", name, b, err, statErr, names)
		}
	}
}

// runbookScript is one script of the runbook, without its first lines.
func runbookScript(t *testing.T, begin, end string) string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(root, "docs/lab/Fence-store.md"))
	must(t, err)
	_, script, _ := strings.Cut(string(b), begin)
	script, _, ok := strings.Cut(script, end)
	if !ok {
		t.Fatalf("no script %q in the runbook", begin)
	}
	return script
}

// The scan itself: each planted launch is found, in every kind of file.
func TestScanFindsPlantedLaunches(t *testing.T) {
	planted := map[string][]string{
		"tools/lab/x.sh": {"vm start hfs-test0", "doas vm -f start hfs-test0", "vm restart hfs-test1", "vm rest hfs-test1", "vm inst hfs-test1 x.iso", "vm _r hfs-test1", "vm startall", "vm starta", `"$VM" start hfs-test0`,
			`"${vm}" start hfs-test0`, "/usr/local/sbin/vm start hfs-test2", "/usr/local/sbin/vm _run hfs-test2", "service vm onestart", "/usr/local/etc/rc.d/vm start",
			`sysrc vm_list="rocky hfs-test0"`, `sysrc vm_list+=" hfs-test0"`, "bhyve -c 2 -m 2G hfs-test0", "/usr/sbin/bhyve -AHP hfs-test0", "bhyveload -m 2G hfs-test0",
			"grub-bhyve hfs-test0", "bhyvectl --vm=hfs-test0 --destroy", "guest_ssh 'shutdown -r now'", "guest_ssh reboot", "vm \\\n start hfs-test0", `if x; then vm start "$1"; fi`},
		"cmd/x/main.go": {`exec.Command("vm", "start", name)`, `exec.Command(vmCommand, "start", name)`, `[]string{"vm", "-f", "start"}`, `exec.Command("/usr/sbin/bhyve", "-c", "2")`},
		"tools/x.py":    {`subprocess.run(['vm', 'start', name])`, `run(["doas", "vm", "start"])`},
		"deploy/x.yaml": {"command: [vm, start, hfs-test0]"},
		"magefile":      {"vm start x"},
		"docs/x.md":     {"run `doas vm start hfs-test0`", "vm rest hfs-test0", "    vm startall"},
	}
	harmless := map[string][]string{
		"tools/lab/x.sh": {"# vm start hfs-test0", "vm stop hfs-test0", "vm list", "start_guest hfs-test0", "shutdown -p now", "vm_starting=1"},
		"docs/x.md":      {"`vm start` returns at once", "vm start rocky"},
		"x_test.go":      {"vm start hfs-test0"},
		"tools/lab/__pycache__/x.cpython-314.pyc": {"vm start hfs-test0"},
		".claude/worktrees/x/tools/lab/vms.sh":    {"vm start hfs-test0"},
	}
	for want, set := range []map[string][]string{harmless, planted} {
		for name, lines := range set {
			for i, line := range lines {
				dir := t.TempDir()
				p := filepath.Join(dir, name)
				must(t, os.MkdirAll(filepath.Dir(p), 0o700))
				must(t, os.WriteFile(p, fmt.Appendf(nil, "first\n%s\nlast\n", line), 0o600))
				if found, _ := scan(t, dir); len(found) != want {
					t.Errorf("%s line %d %q: found %v", name, i, line, found)
				}
			}
		}
	}
}

// The spec names every file of the inventory.
func TestTheSpecListsTheLaunchPaths(t *testing.T) {
	b, err := os.ReadFile(filepath.Join(root, "docs/spec/Fence-store.md"))
	must(t, err)
	_, section, ok := strings.Cut(string(b), "\n### Launch paths\n")
	if !ok {
		t.Fatal("no section Launch paths")
	}
	section, _, _ = strings.Cut(section, "\n## ")
	for line := range inventory {
		if name, _, _ := strings.Cut(line, ": "); !strings.Contains(section, "`"+filepath.Base(name)+"`") {
			t.Errorf("the spec does not list %s", name)
		}
	}
}

// writeProgram: no child of another test may be forked while the file is open for
// writing, for that child would hold it open and running it would fail.
func writeProgram(t *testing.T, path, text string) {
	t.Helper()
	syscall.ForkLock.RLock()
	defer syscall.ForkLock.RUnlock()
	must(t, os.WriteFile(path, []byte(text), 0o700)) //nolint:gosec // a program
}

// Keep the exception rules independent of the inventory labels. Each
// reviewed line is tied to its file and must match in full, so a change
// in the command or its context requires another review.
func validLaunchKind(line string, k kind) bool {
	switch line {
	case `tools/lab/restart-pair-rocky.py: done = subprocess.run(['systemd-run', '--on-active=2', '--timer-property=AccuracySec=100ms', 'systemctl', 'reboot'], capture_output=True, text=True)`:
		return k == aClient
	case `tools/cloud/package-vm.sh: bsd 'shutdown -r now' >/dev/null 2>&1 || true`,
		`tools/lab/cl5_cuts.py: started = vm("start", name, env={**os.environ, "HFS_VM_ARGS": extra})`:
		return k == cloudVM
	case `tools/cloud/three-nodes.sh: grep -q "^$v port" <<<"$running" || { $VM start "$v" 7>&- & pids+=($!); }`,
		`tools/cloud/transactions.sh: $VM start r0 7>&-`,
		`tools/cloud/transactions.sh: [ -e "${HFS_VMS:-$HOME/hfs-vms}/$n/seeded" ] || { $VM start "$n" 7>&- && $VM stop "$n"; }`,
		`tools/cloud/canary.sh: $VM start r0 7>&-`,
		`tools/cloud/canary.sh: [ -e "$vms/$name/seeded" ] || { $VM start "$name" 7>&- && $VM stop "$name"; }`,
		`tools/cloud/takeover.sh: MEM=1536 $VM start r0 7>&-`,
		`tools/cloud/takeover.sh: [ -e "${HFS_VMS:-$HOME/hfs-vms}/$n/seeded" ] || { $VM start "$n" 7>&- && $VM stop "$n"; }`,
		`tools/cloud/rows.sh: [ -e "${HFS_VMS:-$HOME/hfs-vms}/$n/seeded" ] || { $VM start "$n" 7>&- && $VM stop "$n"; }`,
		`tools/cloud/suite-vms.sh: grep -q "^n$n port" <<<"$running" || { "$VM" start "n$n" 7>&- & pids+=($!); }`:
		return k == otherVM
	case `tools/lab/vms.sh: echo 'would run: vm start hfs-test0'`,
		`tools/cloud/package-vm.sh: put "$F" /usr/local/etc/rc.d/vm 0555 <<-S`,
		`tools/cloud/package-vm.sh: yes "before the service vm" "[ \"\$(cat /var/log/vm-start.log)\" = served ]"`,
		`tools/lab/guest-vm-host.sh: if [ "$APPLY" = 0 ]; then echo '+ admission as in vms.sh start-guest0, then vm start hfs-test1'; return 0; fi`,
		`tools/lab/fence-host.sh: others=$(printf '%s\n' "$others" | grep -Ev '^([0-9]+ (bhyve: rocky \(bhyve\)|.*/vm _run rocky *))?$' || true)`,
		`tools/lab/power-cut-host.sh: known=$(bhyve -s help) || refuse 'bhyve -s help failed'`,
		"tools/lab/canary_rehearse.py: ('f3', '`vm list`, `vm switch list`, `vm stop rocky`, `vm start rocky`', 'a request in a file; the workstation switches the Rocky VM off and on'),",
		`tools/lab/canary_rehearse.py: if host == 'f3' and re.search(r'\b(vm|zrepl|swapinfo|bhyvectl|shutdown|reboot)\b(?! *=)', re.sub(r'/\S+', '', cmd)):`:
		return k == onlyText
	default:
		if k == aClient || k == cloudVM || k == onlyText {
			return false
		}
		_, text, _ := strings.Cut(line, ": ")
		return k != otherVM || strings.Contains(text, "vm start rocky;")
	}
}

func TestInventoryExceptionsNeedTheirOwnPathAndLine(t *testing.T) {
	for line, k := range inventory {
		if !validLaunchKind(line, k) {
			t.Errorf("rejected registered kind %d: %s", k, line)
		}
		for _, exception := range []kind{aClient, cloudVM, onlyText} {
			if k != exception && validLaunchKind(line, exception) {
				t.Errorf("kind %d relabelled as exception %d: %s", k, exception, line)
			}
		}
		if k == aClient || k == cloudVM || k == onlyText {
			_, text, _ := strings.Cut(line, ": ")
			if validLaunchKind("elsewhere: "+text, k) || validLaunchKind(line+"; other operation", k) {
				t.Errorf("exception %d covers a different file or line", k)
			}
		}
	}
}

// The lines of kind cloudVM say what is done and not to which VM. That is in these lines: all goes through vm.sh, which
// starts what is in its own folder and logs in on the loopback only.
func TestACloudVMIsReachedOnlyThroughVMSh(t *testing.T) {
	for name, lines := range map[string][]string{
		"tools/lab/cl5_cuts.py":     {`VM = ROOT / "tools/cloud/vm.sh"`, "return subprocess.run([str(VM), *args], text=True, capture_output=True, **kw)"},
		"tools/cloud/package-vm.sh": {`on() { tools/cloud/vm.sh ssh "$@"; }`, `bsd() { on "$F" "$@"; }`},
		"tools/cloud/vm.sh":         {`-o StrictHostKeyChecking=accept-new -o UserKnownHostsFile="$dir/known_hosts" root@127.0.0.1)`, `ssh "${SSH[@]}" "$@"`},
	} {
		b, err := os.ReadFile(filepath.Join(root, name))
		must(t, err)
		var have []string
		for line := range strings.SplitSeq(string(b), "\n") {
			have = append(have, strings.TrimSpace(line))
		}
		for _, want := range lines {
			if !slices.Contains(have, want) {
				t.Errorf("%s has no line %q any more: look again where the entries of kind cloudVM lead", name, want)
			}
		}
	}
}
