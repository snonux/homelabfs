package smokeadapter

// Attacks on the removal that can be repeated: a kill at every change of the first and of
// the second try, a second run that starts in the middle of the first, and arguments that
// point at something else.

import (
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"git.buetow.org/homelabfs/internal/labrunner"
)

// step stands in for the three programs that change something in a removal. Before and after
// each change it counts, and when the count of "at" is reached it runs "do" once.
const countingStep = `#!/bin/sh
real=/usr/bin:/bin
turn() {
	[ -e "$T/at" ] || return 0
	n=$(cat "$T/at")
	if [ "$n" -gt 0 ]; then echo $((n-1)) >"$T/at"; return 0; fi
	unlink "$T/at"; . "$T/do"
}
me=${0##*/}
case "$me $* " in
mv*|rmdir*) turn; PATH=$real "$me" "$@"; s=$?; turn; exit $s;;
*" -delete "*) ;;
*) PATH=$real exec find "$@";;
esac
for a; do shift; [ "$a" = -delete ] && set -- "$@" -depth -print || set -- "$@" "$a"; done
PATH=$real find "$@" >"$T/names.$$"
while IFS= read -r name <&3; do
	turn
	if [ -d "$name" ] && [ ! -L "$name" ]; then PATH=$real rmdir "$name"; else unlink "$name"; fi
done 3<"$T/names.$$"
unlink "$T/names.$$"; turn
`

// removal is a volume whose L10 has done all but remove, and the exact script of it.
type removal struct {
	*machines
	args []string
}

func removable(t *testing.T) *removal {
	t.Helper()
	m := begun(t)
	must(t, os.Rename(m.path(volumeAt, "run.json.removing"), m.path(volumeAt, "run.json")))
	var r made
	must(t, labrunner.ReadJSON(madePath(m.req), &r))
	log, err := os.ReadFile(m.path(volumeAt, "daemon.log"))
	must(t, err)
	for _, name := range []string{"mv", "rmdir", "find"} {
		must(t, writeProgram(m.path("bin", name), countingStep))
	}
	// Neighbours: another volume of the run, another run, and their control directories.
	for _, d := range []string{"db/run/hfs-smoke-run-f1/volume/source", "db/run2/hfs-smoke-run-f0/volume/source", "run/0123456789ab", "db/run/empty"} {
		must(t, os.MkdirAll(m.path(d), 0o700))
		if !strings.HasSuffix(d, "empty") {
			m.file(t, d+"/node.json", "a neighbour's")
		}
	}
	must(t, exec.Command("cp", "-a", m.path("db"), m.path("db.whole")).Run())
	must(t, exec.Command("cp", "-a", m.path("run"), m.path("run.whole")).Run())
	return &removal{m, []string{"run", r.Volume, r.MarkSHA256, r.ConfigSHA256, strings.TrimPrefix(m.control(), "run/"), r.VolumeID, sum(log)}}
}

func (r *removal) whole(t *testing.T) {
	t.Helper()
	for _, d := range []string{"db", "run"} {
		must(t, os.RemoveAll(r.path(d)))
		must(t, exec.Command("cp", "-a", r.path(d+".whole"), r.path(d)).Run())
	}
}

// send runs the script with the arguments, some of them changed.
func (r *removal) send(t *testing.T, change map[int]string) string {
	t.Helper()
	args := append([]string{}, r.args...)
	for i, a := range change {
		args[i-1] = a
	}
	c, err := script{name: "remove", body: removeBody, args: args}.command()
	must(t, err)
	out, _ := exec.Command(r.adapter.ssh, "HostKeyAlias=f0", "timeout -k 5 20 "+c.line).CombinedOutput()
	return string(out)
}

// when runs do at the n-th turn.
func (r *removal) when(t *testing.T, n int, do string) {
	t.Helper()
	r.file(t, "do", do)
	r.file(t, "at", strconv.Itoa(n))
}

// fired reports whether the turn came, and takes it back if not.
func (r *removal) fired(t *testing.T) bool {
	t.Helper()
	if !r.exists("at") {
		return true
	}
	must(t, os.Remove(r.path("at")))
	return false
}

// neighbours says what is there beside the volume.
func (r *removal) neighbours(t *testing.T) string {
	t.Helper()
	var other []string
	for _, line := range strings.Split(r.tree(t), "\n") {
		if !strings.HasPrefix(line, "./"+volumeAt) && !strings.HasPrefix(line, "./"+r.control()) {
			other = append(other, line)
		}
	}
	return strings.Join(other, "\n")
}

func (r *removal) left() bool { return r.exists(volumeAt) || r.exists(r.control()) }

// every is the distance between the turns that are tried: n, which keeps the package within the
// limit of the quick set, or with HFS_ALL_KILLS=1 each of them, which takes some two minutes.
func every(n int) int {
	if os.Getenv("HFS_ALL_KILLS") != "" {
		return 1
	}
	return n
}

const killScript = `kill -9 $PPID; exit 1`

func TestRemovalAttacks(t *testing.T) {
	t.Setenv("SSH_AUTH_SOCK", fakeAgent(t))
	for name, attack := range map[string]func(*testing.T){
		"KilledTwice":        killedTwice,
		"SecondRunMeanwhile": secondRunMeanwhile,
		"SecondRunKilled":    secondRunAndKill,
		"OtherArguments":     otherArguments,
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			attack(t)
		})
	}
}

// The first try is killed at any turn, the second at any of its own; the third ends it. At
// each kill the volume has its mark as long as anything in it is left. Without
// HFS_ALL_KILLS a sample of the pairs.
func killedTwice(t *testing.T) {
	r := removable(t)
	beside := r.neighbours(t)
	mark := func(what string) {
		if entries, _ := os.ReadDir(r.path(volumeAt)); len(entries) != 0 && !r.exists(volumeAt+"/run.json") && !r.exists(volumeAt+"/run.json.removing") {
			t.Errorf("%s: no mark, but %v", what, entries)
		}
		if r.exists(r.control()) && !r.exists(volumeAt+"/run.json") && !r.exists(volumeAt+"/run.json.removing") {
			t.Errorf("%s: the control directory without a mark", what)
		}
	}
	pairs := 0
	for first := 0; ; first += every(2) {
		for second := first * 5 % every(18); ; second += every(18) {
			what := "killed at " + strconv.Itoa(first) + " and " + strconv.Itoa(second)
			r.whole(t)
			r.when(t, first, killScript)
			r.send(t, nil)
			if !r.fired(t) {
				if first < 15 || pairs < 3 {
					t.Errorf("only %d turns, %d pairs: this tests too little", first, pairs)
				}
				return
			}
			mark(what)
			r.when(t, second, killScript)
			said := r.send(t, nil)
			again := r.fired(t)
			mark(what)
			if again {
				pairs++
				said = r.send(t, nil)
			}
			if !strings.HasSuffix(said, "remove done\n") || r.left() || r.neighbours(t) != beside {
				t.Errorf("%s: %q\n%s", what, said, r.tree(t))
			}
			if !again {
				break
			}
		}
	}
}

// secondLine writes down the script as the host gets it, to be run inside another one.
func (r *removal) secondLine(t *testing.T) {
	t.Helper()
	ssh, err := os.ReadFile(r.adapter.ssh)
	must(t, err)
	const run = `| sh -c "$line" >"$T/out" 2>"$T/err"`
	if !strings.Contains(string(ssh), run) {
		t.Fatal("another fake ssh")
	}
	writer := filepath.Join(t.TempDir(), "ssh")
	must(t, writeProgram(writer, strings.Replace(string(ssh), run, `>/dev/null; printf '%s\n' "$line" >"$T/second"; exit 0; :`, 1)))
	real := r.adapter.ssh
	r.adapter.ssh = writer
	r.send(t, nil)
	r.adapter.ssh = real
	if !r.exists("second") {
		t.Fatal("no second script")
	}
}

// A whole second run comes at any turn of the first. Whatever the two say, "done" is true,
// one more run ends what is left, and nothing beside the volume changes.
func secondRunMeanwhile(t *testing.T) {
	r := removable(t)
	beside := r.neighbours(t)
	r.secondLine(t)
	locked, finished := 0, 0
	for turn := 0; ; turn += every(4) {
		r.whole(t)
		r.when(t, turn, `sh "$T/second" >"$T/second.out" 2>&1 </dev/null; ls -d "$T/`+volumeAt+`" "$T/`+r.control()+`" >"$T/second.left" 2>/dev/null`)
		one := r.send(t, nil)
		if !r.fired(t) {
			break
		}
		out, err := os.ReadFile(r.path("second.out"))
		must(t, err)
		left, err := os.ReadFile(r.path("second.left"))
		must(t, err)
		two := string(out)
		if strings.Contains(two, "its lock is taken") {
			locked++
		}
		if strings.HasSuffix(two, "remove done\n") {
			finished++
			if len(left) != 0 {
				t.Errorf("turn %d: the second says done, there is %s", turn, left)
			}
		}
		if strings.HasSuffix(one, "remove done\n") && r.left() {
			t.Errorf("turn %d: the first says done, there is\n%s", turn, r.tree(t))
		}
		if !strings.HasSuffix(one, "remove done\n") {
			t.Logf("turn %d: the first says %q", turn, one)
		}
		if said := r.send(t, nil); !strings.HasSuffix(said, "remove done\n") || r.left() || r.neighbours(t) != beside {
			t.Errorf("turn %d: the third says %q\n%s", turn, said, r.tree(t))
		}
	}
	if locked == 0 || finished == 0 {
		t.Errorf("the second one was locked out %d times and ended %d: this tests too little", locked, finished)
	}
	t.Logf("locked out %d times, ended %d", locked, finished)
}

// The shell of the first dies while its find goes on, as after a kill of the shell alone; a
// second run comes at once.
func secondRunAndKill(t *testing.T) {
	r := removable(t)
	beside := r.neighbours(t)
	for turn := 0; ; turn += every(5) {
		r.whole(t)
		r.when(t, turn, `kill -9 $PPID`)
		r.send(t, nil)
		if !r.fired(t) {
			break
		}
		r.send(t, nil)
		// The rest of the first ends in a moment.
		for range 3 {
			if said := r.send(t, nil); strings.HasSuffix(said, "remove done\n") {
				break
			}
		}
		if r.left() || r.neighbours(t) != beside {
			t.Errorf("turn %d:\n%s", turn, r.tree(t))
		}
	}
}

// Arguments of something else, before the removal and after it has begun, from a person who
// calls the written script. Nothing goes that is not the volume's.
func otherArguments(t *testing.T) {
	r := removable(t)
	beside := r.neighbours(t)
	const zeros = "0000000000000000000000000000000000000000000000000000000000000000"
	for _, begun := range []bool{false, true} {
		for name, change := range map[string]map[int]string{
			"another volume": {2: "hfs-smoke-run-f1"}, "another run": {1: "run2"}, "the parent": {2: ".."}, "the run itself": {2: "."},
			"another mark": {3: zeros}, "another configuration": {4: zeros}, "another UUID": {6: "11111111-1111-4111-8111-111111111111"}, "another log": {7: zeros},
			"the control root": {5: "."}, "above the control root": {5: ".."},
		} {
			r.whole(t)
			if begun {
				must(t, os.Rename(r.path(volumeAt, "run.json"), r.path(volumeAt, "run.json.removing")))
			}
			before := r.tree(t)
			said := r.send(t, change)
			if r.neighbours(t) != beside {
				t.Errorf("%s, begun %v: %q; a neighbour changed\n%s", name, begun, said, r.tree(t))
			}
			if r.tree(t) != before {
				t.Errorf("%s, begun %v: %q; changed\n%s", name, begun, said, r.tree(t))
			}
			if strings.HasSuffix(said, "remove done\n") {
				t.Errorf("%s, begun %v: done", name, begun)
			}
		}
	}
}
