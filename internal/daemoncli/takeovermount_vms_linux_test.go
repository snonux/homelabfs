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
// line behind the others in a log. The slowest round is the one that waited for the takeover.
const labRounds = `import os, sys, time
d, stop = sys.argv[1:3]
def put(path, flags, data):
    fd = os.open(path, os.O_WRONLY | os.O_CREAT | flags, 0o644)
    assert os.write(fd, data) == len(data)
    os.fsync(fd)
    os.close(fd)
n = 0
while not os.path.exists(stop):
    start = time.time()
    os.mkdir(d + "/dir")
    put(d + "/new", os.O_EXCL, (b"round %d " % n) * 400)
    os.rename(d + "/new", d + "/saved")
    put(d + "/log", os.O_APPEND, b"%d\n" % n)
    os.rmdir(d + "/dir")
    assert open(d + "/saved", "rb").read() == (b"round %d " % n) * 400, n
    assert open(d + "/log").read() == "".join("%d\n" % i for i in range(n + 1)), n
    print("ROUND", n, "%.1f" % (time.time() - start), flush=True)
    n += 1
print("ALL", n, flush=True)
`

// rounds are the times that the rounds of the Linux client took so far, and whether its program has ended well.
func (x *takeoverVMs) rounds() (took []float64, all bool) {
	x.t.Helper()
	out := string(x.on(3, nil, "cat "+x.dir+"/rounds"))
	for line := range strings.Lines(out) {
		f := strings.Fields(line)
		switch {
		case len(f) == 3 && f[0] == "ROUND":
			s, err := strconv.ParseFloat(f[2], 64)
			if err != nil || f[1] != itoa(len(took)) {
				x.t.Fatalf("%q behind %d rounds", line, len(took))
			}
			took = append(took, s)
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

// A Linux client has the volume mounted at C, with a hard mount, and changes it all the time. Node A loses its power, and C takes over with
// B. The client gets no error: the call that was under way waits, is done once, and the program goes on. What was written through A is there.
func TestLabTakeoverMountThreeVMs(t *testing.T) {
	x := newTakeoverVMsWith(t, func(c *Config, listen string) {
		withVMTakeover(c, listen)
		withLabMount(c, listen)
		c.AllOriginNFSLabTakeover, c.AllOriginNamelessEnd = true, true // each round removes a file, and the volume has 64 KiB
	}, false)
	x.opened()
	x.on(3, nil, "mkdir -p -m 700 "+x.dir)
	a, c, _ := x.mountFormed(labMountOptions)
	x.on(3, nil, "mkdir "+a+"/through-a && echo of A >"+a+"/through-a/file && sync -f "+a+"/through-a/file && umount "+a)
	x.newGuests()
	x.put(3, "rounds.py", strings.NewReader(labRounds))
	x.on(3, nil, "cd "+x.dir+" && mkdir "+c+"/work && : >rounds && { setsid nohup python3 rounds.py "+c+"/work "+x.dir+"/stop >rounds 2>&1 </dev/null & }")
	x.moreRounds(5)

	t.Log("A loses its power")
	x.gone[0] = true
	x.host("cut", 0)
	x.finishes(x.begins(""), func() {
		before, _ := x.rounds()
		time.Sleep(10 * time.Second)
		if now, _ := x.rounds(); len(now) != len(before) {
			t.Errorf("a round ended while no node leads: %d and %d", len(before), len(now))
		}
	})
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
	t.Logf("%d rounds, and the slowest took %.0f s", len(took), slowest)
	if slowest < 60 {
		t.Error("no round met the takeover")
	}
	if got := string(x.on(3, nil, "cat "+c+"/through-a/file && ls "+c+"/work && wc -l <"+c+"/work/log")); got != fmt.Sprintf("of A\nlog\nsaved\n%d\n", len(took)) {
		t.Errorf("behind the takeover: %q", got)
	}
	x.on(3, nil, "umount "+c)
}
