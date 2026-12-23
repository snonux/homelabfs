package vmproc

import (
	"context"
	"encoding/binary"
	"errors"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"testing"
	"time"
)

// machine is a process table in memory.
type machine struct {
	host
	procs  map[int]process
	titles map[int]string
	fail   error
	hidden bool   // PIDs asked for alone are said to exist
	looked func() // before each look
}

func (m *machine) look(context.Context) (host, []process, error) {
	if m.looked != nil {
		m.looked()
	}
	var all []process
	for _, p := range m.procs {
		all = append(all, p)
	}
	return m.host, all, m.fail
}

func (m *machine) title(pid int) (string, error) {
	title, ok := m.titles[pid]
	if !ok {
		return "", errors.New("no such process")
	}
	return title, nil
}

func (m *machine) absent(pid int) (bool, error) {
	_, ok := m.procs[pid]
	return !ok && !m.hidden, nil
}

func (m *machine) run(pid int, started time.Duration, title string) {
	m.procs[pid] = process{pid: pid, started: started, comm: "bhyve"}
	m.titles[pid] = title
}

func (m *machine) end(pid int) { delete(m.procs, pid); delete(m.titles, pid) }

func newMachine() (*machine, *Observer) {
	m := &machine{host: host{uuid: "8a6c2f10-2222-4333-8444-555555555555", boot: [16]byte{1}}, procs: map[int]process{}, titles: map[int]string{}}
	m.procs[0] = process{comm: "kernel"}
	m.procs[1] = process{pid: 1, started: time.Second, comm: "init"}
	m.run(500, 50*time.Second, "bhyve: other\x00")
	m.run(700, 70*time.Second, "bhyve: rocky\x00")
	return m, &Observer{vm: "rocky", sys: m}
}

func must(t *testing.T, o *Observer) string {
	t.Helper()
	name, err := o.Current(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	return name
}

func wantEnded(t *testing.T, o *Observer, name string, want bool) {
	t.Helper()
	if over, err := o.Ended(t.Context(), name); err != nil || over != want {
		t.Fatalf("ended %v %v, want %v", over, err, want)
	}
}

func wantUnclear(t *testing.T, what string, o *Observer, name string) {
	t.Helper()
	if over, err := o.Ended(t.Context(), name); !errors.Is(err, ErrUnclear) || over {
		t.Errorf("%s: ended %v %v, want unclear", what, over, err)
	}
}

// TestGuestReboot: the process of a rebooted guest is another one, whatever its PID.
func TestGuestReboot(t *testing.T) {
	m, o := newMachine()
	first := must(t, o)
	if again := must(t, o); again != first {
		t.Fatal(first, again)
	}
	wantEnded(t, o, first, false)

	m.end(700)
	wantEnded(t, o, first, true)
	if _, err := o.Current(t.Context()); !errors.Is(err, ErrNone) {
		t.Fatal(err)
	}

	m.run(700, 90*time.Second, "bhyve: rocky\x00") // the same PID again
	second := must(t, o)
	if second == first {
		t.Fatal("the same name for another process")
	}
	wantEnded(t, o, first, true)
	wantEnded(t, o, second, false)

	m.end(700)
	m.procs[700] = process{pid: 700, started: 95 * time.Second, comm: "sh", uid: 1001, ruid: 1001, sid: 1001}
	wantEnded(t, o, second, true)
	m.end(700)

	m.run(800, 99*time.Second, "bhyve: rocky\x00")
	third := must(t, o)
	m.boot = [16]byte{2} // the host reboots; the same PID and start come again
	wantEnded(t, o, third, true)
	if after := must(t, o); after == third {
		t.Fatal("the same name after the host's reboot")
	}
}

// TestDoubtIsNeverAnEnd: each answer that is not certain is an error.
func TestDoubtIsNeverAnEnd(t *testing.T) {
	for what, change := range map[string]func(*machine){
		"the look fails":         func(m *machine) { m.fail = errors.New("denied") },
		"init is hidden":         func(m *machine) { delete(m.procs, 1) },
		"init is not root's":     func(m *machine) { m.procs[1] = process{pid: 1, started: time.Second, comm: "init", uid: 5} },
		"another PID 1":          func(m *machine) { m.procs[1] = process{pid: 1, started: time.Second, comm: "sh"} },
		"start times moved":      func(m *machine) { m.procs[1] = process{pid: 1, started: 2 * time.Second, comm: "init"} },
		"another machine":        func(m *machine) { m.uuid = "99999999-2222-3333-4444-555555555555"; m.boot = [16]byte{9} },
		"no host UUID":           func(m *machine) { m.uuid = "" },
		"zero host UUID":         func(m *machine) { m.uuid = "00000000-0000-0000-0000-000000000000" },
		"zero boot ID":           func(m *machine) { m.boot = [16]byte{} },
		"an older process":       func(m *machine) { m.run(700, 60*time.Second, "bhyve: rocky") },
		"absent only from table": func(m *machine) { m.hidden = true },
	} {
		m, o := newMachine()
		name := must(t, o)
		if what != "an older process" {
			m.end(700)
		}
		change(m)
		wantUnclear(t, what, o, name)
	}
	m, o := newMachine()
	name := must(t, o)
	p := m.procs[700]
	p.zombie = true
	m.procs[700] = p
	wantEnded(t, o, name, false) // not reaped yet
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if over, err := o.Ended(ctx, name); err == nil || over {
		t.Error("cancelled:", over, err)
	}
}

// TestLaunchNames: only a name this package made counts.
func TestLaunchNames(t *testing.T) {
	m, o := newMachine()
	name := must(t, o)
	m.end(700)
	wantEnded(t, o, name, true)
	for _, bad := range []string{"", "x", name + " ", name + "x", " " + name, strings.Replace(name, "bhyve/1", "bhyve/2", 1), strings.Replace(name, " 700 ", " 0700 ", 1),
		strings.Replace(name, " 700 ", " 1 ", 1), strings.Replace(name, " 700 ", " -7 ", 1), strings.Replace(name, "01000000", "0100", 1), strings.Replace(name, " 70000000000", " 0", 1)} {
		if bad == name {
			t.Fatal("not changed:", bad)
		}
		wantUnclear(t, bad, o, bad)
	}
}

// TestCurrentNeedsOneCertainProcess.
func TestCurrentNeedsOneCertainProcess(t *testing.T) {
	for what, c := range map[string]struct {
		change func(*machine)
		err    error
	}{
		"none":                   {func(m *machine) { m.end(700) }, ErrNone},
		"two":                    {func(m *machine) { m.run(701, 71*time.Second, "bhyve: rocky") }, ErrUnclear},
		"one names no VM":        {func(m *machine) { m.run(701, 71*time.Second, "/usr/sbin/bhyve\x00-M\x00rocky\x00") }, ErrUnclear},
		"an empty title":         {func(m *machine) { m.titles[500] = "" }, ErrUnclear},
		"an unread title":        {func(m *machine) { delete(m.titles, 500) }, ErrUnclear},
		"a longer name":          {func(m *machine) { m.titles[700] = "bhyve: rocky-old" }, ErrNone},
		"only a zombie":          {func(m *machine) { p := m.procs[700]; p.zombie = true; m.procs[700] = p }, ErrNone},
		"another user's":         {func(m *machine) { p := m.procs[700]; p.uid, p.ruid, p.sid = 7, 7, 7; m.procs[700] = p }, ErrNone},
		"started by a user":      {func(m *machine) { p := m.procs[700]; p.ruid = 7; m.procs[700] = p }, ErrNone}, // set-user-ID
		"another program":        {func(m *machine) { p := m.procs[700]; p.comm = "sh"; m.procs[700] = p }, ErrNone},
		"no start time":          {func(m *machine) { p := m.procs[700]; p.started = 0; m.procs[700] = p }, ErrUnclear},
		"the look fails":         {func(m *machine) { m.fail = errors.New("denied") }, ErrUnclear},
		"init is hidden":         {func(m *machine) { delete(m.procs, 1) }, ErrUnclear},
		"the VM restarts midway": {func(m *machine) { n := 0; m.looked = func() { restartAtSecond(m, &n) } }, ErrUnclear},
	} {
		m, o := newMachine()
		c.change(m)
		if name, err := o.Current(t.Context()); !errors.Is(err, c.err) || name != "" {
			t.Errorf("%s: %q %v, want %v", what, name, err, c.err)
		}
	}
	// A user's process cannot make the answer unclear.
	m, o := newMachine()
	name := must(t, o)
	m.procs[900] = process{pid: 900, started: 80 * time.Second, comm: "bhyve", uid: 7, ruid: 7, sid: 7}
	if must(t, o) != name {
		t.Fatal("another user's process counted")
	}
}

func restartAtSecond(m *machine, n *int) {
	if *n++; *n == 2 {
		m.run(700, 75*time.Second, "bhyve: rocky")
	}
}

func entry(pid, uid uint32, start time.Duration, stat byte, comm string) []byte {
	raw := make([]byte, kinfoSize)
	binary.LittleEndian.PutUint32(raw, kinfoSize)
	for at, v := range map[int]uint32{kinfoPID: pid, kinfoUID: uid, kinfoRUID: uid + 1, kinfoSVUID: uid + 2} {
		binary.LittleEndian.PutUint32(raw[at:], v)
	}
	copy(raw[kinfoStart:], timeval(start))
	raw[kinfoStat] = stat
	copy(raw[kinfoComm:kinfoComm+commSize-1], comm)
	return raw
}

func timeval(d time.Duration) []byte {
	return binary.LittleEndian.AppendUint64(binary.LittleEndian.AppendUint64(nil, uint64(d/time.Second)), uint64(d%time.Second/time.Microsecond))
}

// TestDecodeTable, and a clock that is set changes no start.
func TestDecodeTable(t *testing.T) {
	const up = 70*time.Second + 123456*time.Microsecond
	for _, boot := range []time.Duration{1_790_000_000 * time.Second, 1_790_003_600*time.Second + 999_999*time.Microsecond} {
		all, err := decodeTable(append(entry(1, 0, boot+time.Second, 3, "init"), entry(700, 5, boot+up, statZombie, "bhyve")...), boot)
		if err != nil || len(all) != 2 || all[0] != (process{pid: 1, started: time.Second, ruid: 1, sid: 2, comm: "init"}) ||
			all[1] != (process{pid: 700, started: up, uid: 5, ruid: 6, sid: 7, zombie: true, comm: "bhyve"}) {
			t.Fatalf("%+v %v", all, err)
		}
	}
	for what, change := range map[string]func([]byte) []byte{
		"short":    func(b []byte) []byte { return b[:len(b)-1] },
		"empty":    func([]byte) []byte { return nil },
		"size":     func(b []byte) []byte { b[0]++; return b },
		"layout":   func(b []byte) []byte { b[4]++; return b },
		"pid":      func(b []byte) []byte { b[kinfoPID+3] = 0x80; return b },
		"usec":     func(b []byte) []byte { b[kinfoStart+11] = 1; return b },
		"seconds":  func(b []byte) []byte { b[kinfoStart+7] = 1; return b },
		"unending": func(b []byte) []byte { copy(b[kinfoComm:], strings.Repeat("x", commSize)); return b },
	} {
		if all, err := decodeTable(change(entry(1, 0, time.Second, 3, "init")), 0); err == nil {
			t.Error(what, all)
		}
	}
}

// TestNewRefuses other systems and names that bhyve would not show in one word.
func TestNewRefuses(t *testing.T) {
	for _, vm := range []string{"", "a b", "-x", "a\x00", strings.Repeat("a", 65), "../a"} {
		if _, err := New(vm, testClient); err == nil {
			t.Errorf("accepted %q", vm)
		}
	}
	if _, err := New("rocky", testClient); (runtime.GOOS == "freebsd" && runtime.GOARCH == "amd64") != (err == nil) || err != nil && !errors.Is(err, ErrUnsupported) {
		t.Error(err)
	}
}

// TestReadsOnly: the package has nothing with which to signal or trace a process, or to
// set a sysctl. Every use of the unix package is named here. It starts a process in one
// place, and TestClientIsTheVM's network knows the only three commands: each one reads.
func TestReadsOnly(t *testing.T) {
	files, err := filepath.Glob("*.go")
	if err != nil {
		t.Fatal(err)
	}
	if len(files) == 0 { // "go test" always runs in the package's directory
		t.Skip("TestReadsOnly reads the package's sources, and there are none here")
	}
	used := regexp.MustCompile(`\b(?:unix|syscall|os|exec|net)\.\w+`)
	allowed := map[string]bool{"net.Interfaces": true, "unix.Sysctl": true, "unix.SysctlRaw": true, "unix.SysctlUint32": true, "unix.ESRCH": true, "os.Getpid": true, "os.Geteuid": true, "os.Getuid": true}
	read, started := 0, 0
	for _, name := range files {
		if strings.HasSuffix(name, "_test.go") {
			continue
		}
		read++
		raw, err := os.ReadFile(name)
		if err != nil {
			t.Fatal(err)
		}
		for _, use := range used.FindAllString(string(raw), -1) {
			if name == "client.go" && use == "exec.CommandContext" {
				started++
			} else if !allowed[use] {
				t.Errorf("%s uses %s", name, use)
			}
		}
	}
	if read != 5 || started != 1 {
		t.Error("files:", read, "places that start a command:", started)
	}
}
