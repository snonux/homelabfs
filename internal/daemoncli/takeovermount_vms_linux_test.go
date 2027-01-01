package daemoncli

import (
	"fmt"
	"strconv"
	"strings"
	"testing"
	"time"
)

// labRounds changes names and files through one mount without an end, until the file of the second argument is there. Each change is
// one that fails, or shows, if it is done twice or told as not done: a folder, a new file that must not exist, a rename, a removal, and a
// line behind the others in a log. The slowest round is the one that waited for the takeover. With a third argument the daemon at the mount
// starts again: a call that waited for that may be told of what it did itself (Lab-mount.md, "Over a takeover"). It says TWICE then and goes on.
// rounds reads over that line, so only a person who looks at the output sees how often it was. ROUND_TIMES makes the files smaller and ROUND_PAUSE the
// rounds rarer, for a volume that keeps the room of a removed file.
const labRounds = `import os, sys, time
d, stop = sys.argv[1:3]
times, pause = int(os.environ.get("ROUND_TIMES", "400")), float(os.environ.get("ROUND_PAUSE", "0"))
def once(f, *a):
    start = time.time()
    try:
        return f(*a)
    except (FileExistsError, FileNotFoundError) as e:
        if len(sys.argv) < 4 or time.time() - start < 30:
            raise
        print("TWICE", f.__name__, flush=True)
def put(path, flags, data):
    fd = once(os.open, path, os.O_WRONLY | os.O_CREAT | flags, 0o644)
    if fd is None:
        fd = os.open(path, os.O_WRONLY)
    assert os.write(fd, data) == len(data)
    os.fsync(fd)
    os.close(fd)
n = 0
while not os.path.exists(stop):
    start = time.time()
    once(os.mkdir, d + "/dir")
    put(d + "/new", os.O_EXCL, (b"round %d " % n) * times)
    once(os.rename, d + "/new", d + "/saved")
    put(d + "/log", os.O_APPEND, b"%d\n" % n)
    once(os.rmdir, d + "/dir")
    assert open(d + "/saved", "rb").read() == (b"round %d " % n) * times, n
    assert open(d + "/log").read() == "".join("%d\n" % i for i in range(n + 1)), n
    print("ROUND", n, "%.1f" % (time.time() - start), flush=True)
    n += 1
    time.sleep(pause)
print("ALL", n, flush=True)
`

// rounds are the times that the rounds of the Linux client took so far, and whether its program has ended well.
func (x *takeoverVMs) rounds() (took []float64, all bool) {
	x.t.Helper()
	return x.roundsIn("rounds")
}

// roundsIn is rounds of the program that writes into that file.
func (x *takeoverVMs) roundsIn(file string) (took []float64, all bool) {
	x.t.Helper()
	out := string(x.on(3, nil, "cat "+x.dir+"/"+file))
	for line := range strings.Lines(out) {
		f := strings.Fields(line)
		switch {
		case len(f) == 3 && f[0] == "ROUND":
			s, err := strconv.ParseFloat(f[2], 64)
			if err != nil || f[1] != itoa(len(took)) {
				x.t.Fatalf("%q behind %d rounds", line, len(took))
			}
			took = append(took, s)
		case len(f) == 2 && f[0] == "TWICE":
		case len(f) == 2 && f[0] == "ALL":
			return took, f[1] == itoa(len(took))
		default:
			x.t.Fatalf("the program of the Linux client: %s", out)
		}
	}
	return took, false
}

func (x *takeoverVMs) moreRounds(more int) {
	x.t.Helper()
	took, _ := x.rounds()
	want := len(took) + more
	x.until("rounds of the Linux client", func() error {
		if now, _ := x.rounds(); len(now) < want {
			return fmt.Errorf("%d of %d", len(now), want)
		}
		return nil
	})
}

// roundsAtC forms the volume, writes a file through a mount at A, and starts the program of the Linux client in a hard mount at C.
func roundsAtC(t *testing.T, more string) (x *takeoverVMs, c string) {
	t.Helper()
	return roundsAtCWith(t, more, "", func(c *Config) { c.AllOriginNamelessEnd = true }) // each round removes a file, and the volume has 64 KiB
}

// roundsAtCWith is roundsAtC with another setting, and with an environment of the program.
func roundsAtCWith(t *testing.T, more, environment string, set func(*Config), changes ...func(*takeoverVMs)) (x *takeoverVMs, c string) {
	t.Helper()
	x = newTakeoverVMsWith(t, func(c *Config, listen string) {
		withVMTakeover(c, listen)
		withLabMount(c, listen)
		c.AllOriginNFSLabTakeover = true
		set(c)
	}, false, changes...)
	x.opened()
	x.on(3, nil, "mkdir -p -m 700 "+x.dir)
	a, c, _ := x.mountFormed(labMountOptions)
	x.on(3, nil, "mkdir "+a+"/through-a && echo of A >"+a+"/through-a/file && sync -f "+a+"/through-a/file && umount "+a)
	x.newGuests()
	x.put(3, "rounds.py", strings.NewReader(labRounds))
	x.on(3, nil, "cd "+x.dir+" && mkdir "+c+"/work && : >rounds && { setsid nohup env "+environment+" python3 rounds.py "+c+"/work "+x.dir+"/stop"+more+" >rounds 2>&1 </dev/null & }")
	x.moreRounds(5)
	return x, c
}

// noRound is the wait of finishes: no round ends while no node leads.
func (x *takeoverVMs) noRound() {
	before, _ := x.rounds()
	time.Sleep(10 * time.Second)
	if now, _ := x.rounds(); len(now) != len(before) {
		x.t.Errorf("a round ended while no node leads: %d and %d", len(before), len(now))
	}
}

// roundsEnd ends the program behind the takeover, and looks at what it and the client of A left.
func (x *takeoverVMs) roundsEnd(c string) {
	x.t.Helper()
	x.moreRounds(5)
	x.on(3, nil, "touch "+x.dir+"/stop")
	var took []float64
	x.until("the end of the program", func() (err error) {
		var all bool
		if took, all = x.rounds(); !all {
			err = fmt.Errorf("%d rounds", len(took))
		}
		return err
	})
	slowest := 0.0
	for _, s := range took {
		slowest = max(slowest, s)
	}
	x.t.Logf("%d rounds, and the slowest took %.0f s", len(took), slowest)
	if slowest < 60 {
		x.t.Error("no round met the takeover")
	}
	if got := string(x.on(3, nil, "cat "+c+"/through-a/file && ls "+c+"/work && wc -l <"+c+"/work/log")); got != fmt.Sprintf("of A\nlog\nsaved\n%d\n", len(took)) {
		x.t.Errorf("behind the takeover: %q", got)
	}
	x.on(3, nil, "umount "+c)
}

// A Linux client has the volume mounted at C, with a hard mount, and changes it all the time. Node A loses its power, and C takes over with
// B. The client gets no error: the call that was under way waits, is done once, and the program goes on. What was written through A is there.
func TestLabTakeoverMountThreeVMs(t *testing.T) {
	x, c := roundsAtC(t, "")
	t.Log("A loses its power")
	x.gone[0] = true
	x.host("cut", 0)
	x.finishes(x.begins(""), x.noRound)
	x.roundsEnd(c)
}

// The same client, and C alone loses its power, or all three nodes do. They start again, and serve nothing until the one command at C. Then
// the mount of the client goes on by itself.
func TestLabTakeoverMountBackThreeVMs(t *testing.T) {
	t.Run("C", func(t *testing.T) { mountComesBack(t, " --stops-recorded", 2) })
	t.Run("all", func(t *testing.T) { mountComesBack(t, " --cold", 0, 1, 2) })
}

// The same client. The daemon of B ends in order and that of C by kill -9, and each starts again in its VM, which runs on. Then A loses its
// power. The daemons say themselves that the ones before them are over, so the broker stops no VM of the pair and is asked for none.
func TestLabTakeoverMountDaemonsBackThreeVMs(t *testing.T) {
	x, c := roundsAtC(t, " again")
	for i, signal := range []string{"TERM", "KILL"} {
		m := i + 1
		t.Logf("the daemon of %s ends by %s", x.names[m], signal)
		x.gone[m] = true
		x.on(m, nil, "p=$(cat "+x.dir+"/pid) && kill -"+signal+" $p && { pwait -t 120 $p || ! kill -0 $p; }")
		x.relaunches(m)
		x.logged(m, "started again")
	}
	x.gone[0] = true
	x.host("cut", 0)
	x.brokerStops(0)
	x.noRound()
	x.finishes(x.begins(" --cold"), x.noRound)
	x.logged(2, labReady)
	x.roundsEnd(c)
	for _, m := range []int{1, 2} {
		if _, fenced, err := x.fences.Fenced(x.names[m]); err != nil || fenced {
			t.Errorf("the VM of %s was stopped: %v, %v", x.names[m], fenced, err)
		}
	}
}

// mountComesBack cuts these nodes, and starts all but A again.
func mountComesBack(t *testing.T, how string, cut ...int) {
	x, c := roundsAtC(t, " again")
	for _, m := range cut {
		t.Logf("%s loses its power", x.names[m])
		x.gone[m] = true
		x.host("cut", m)
	}
	for _, m := range cut {
		x.brokerStops(m)
		if m == 0 {
			continue
		}
		if err := x.startsGuest(m); err != nil {
			t.Fatal(err)
		}
		x.relaunches(m)
		x.logged(m, "started again") // B says that it is B
	}
	x.gone[0] = true // the takeover stops it, if nothing did
	x.noRound()
	x.finishes(x.begins(how), x.noRound)
	x.logged(2, labReady)
	x.roundsEnd(c)
}
