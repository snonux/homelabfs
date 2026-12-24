package daemoncli

import (
	"bufio"
	"bytes"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"math/rand/v2"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/failpoint"
	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/fsservice"
	"git.buetow.org/homelabfs/internal/nfsbudget"
	"golang.org/x/sys/unix"
)

// Review of rc5: real SIGKILLs at random moments, also during the start, with the
// key changed at random before every start. The redo bound is ten intervals. Every
// start must serve, and serve each acknowledged write.

const soakEnv = "HFS_RC5_REVIEW_SOAK"

type soakRun struct {
	Config Config
	Seed   uint64
	Slow   bool // each commit takes 60 ms longer
}

// soakSize is how long the soak runs. The sample has a quarter of the bound, so a
// run needs a quarter of the time to get past it.
type soakSize struct {
	interval int64
	rounds   int
	serve    int // ms, the longest that a child serves before its kill
}

func soak() soakSize {
	if rc5Long() {
		return soakSize{interval: 256 << 10, rounds: 45, serve: 2500} // a bound of forty writes of the largest IO size
	}
	return soakSize{interval: 64 << 10, rounds: 16, serve: 700}
}

func openSoak(t *testing.T, c Config) (*localService, error) {
	t.Helper()
	return openLocalWith(t.Context(), c, func(v volumeIdentity) (fsservice.Config, error) {
		fc, err := nfsServiceConfig(v, nfsbudget.Default())
		fc.Storage.IntervalBytes = soak().interval
		return fc, err
	})
}

// repairSoak cuts the half frame that a kill in the middle of a write left, with the
// operator's command. The next start must serve every acknowledged write.
func repairSoak(t *testing.T, config string) {
	t.Helper()
	run := func(confirm string) string {
		said, err := repairTailCLI(t, config, confirm)
		// A child of another volume can hold a copy of the lock until its exec.
		for end := time.Now().Add(5 * time.Second); err != nil && strings.Contains(err.Error(), "refused: C1: ") && time.Now().Before(end); {
			time.Sleep(5 * time.Millisecond)
			said, err = repairTailCLI(t, config, confirm)
		}
		if err != nil {
			t.Fatalf("repair of a kill in the middle of a write: %v", err)
		}
		return said
	}
	if said := run(planDigest(t, run(""))); !strings.HasPrefix(said, "done: ") {
		t.Fatal(said)
	}
}

// TestRC5ReviewSoakChild is the process that is killed.
func TestRC5ReviewSoakChild(t *testing.T) {
	raw := os.Getenv(soakEnv)
	if raw == "" {
		t.Skip("child: run only by TestRC5ReviewKeyChangedKills")
	}
	var spec soakRun
	if err := json.Unmarshal([]byte(raw), &spec); err != nil {
		t.Fatal(err)
	}
	if spec.Slow {
		reg, ctl := failpoint.NewForTesting()
		if _, err := ctl.Enable(failpoint.StorageCommitFlushed, failpoint.Rule{Action: failpoint.Sleep, Duration: 60 * time.Millisecond}); err != nil {
			t.Fatal(err)
		}
		trimFailpoints = reg
	}
	l, err := openSoak(t, spec.Config)
	if err != nil {
		fmt.Printf("refused %v\n", err)
		os.Exit(3)
	}
	h := numbered(t, l, false)
	at := readNumber(t, l, h)
	fmt.Printf("started %d %+v\n", at, l.start)
	info := l.service.FrontendInfo()
	big := make([]byte, 64<<10)
	r := rand.New(rand.NewPCG(spec.Seed, 2))
	for i := at + 1; ; i++ {
		switch mode := (i / 60) % 3; mode {
		case 0: // bursts of the largest IO, the number at its start
			binary.BigEndian.PutUint64(big, i)
			code := try(t, l, fsapi.Command{Operation: fsapi.Write, Handle: h, Generation: info.Generation, Data: big})
			if code != fsapi.OK {
				fmt.Printf("answer %v\n", code)
				select {}
			}
		default:
			if mode == 1 { // small frames only
				for range r.IntN(8) {
					if code := chmodRoot(t, l); code != fsapi.OK {
						fmt.Printf("answer %v\n", code)
						select {}
					}
				}
			}
			code := try(t, l, fsapi.Command{Operation: fsapi.Write, Handle: h, Generation: info.Generation, Data: binary.BigEndian.AppendUint64(nil, i)})
			if code != fsapi.OK {
				fmt.Printf("answer %v\n", code)
				select {}
			}
		}
		fmt.Printf("acknowledged %d\n", i)
	}
}

func TestRC5ReviewKeyChangedKills(t *testing.T) {
	t.Parallel()
	const volumes = 4
	size := soak()
	for seed := range uint64(volumes) {
		t.Run(fmt.Sprint("seed", seed), func(t *testing.T) {
			t.Parallel()
			r := rand.New(rand.NewPCG(seed, 1))
			c, config := nfsFixture(t, validNFS)
			l, err := openSoak(t, c)
			if err != nil {
				t.Fatal(err)
			}
			writeNumber(t, l, numbered(t, l, true), 1)
			closeTrimVolume(t, l)
			acked, inStart, kept, repaired, answers := uint64(1), 0, 0, 0, map[string]int{}
			for round := range size.rounds {
				c.Trim = r.IntN(2) == 0
				if round < 4 {
					c.Trim = true // so that most rounds run over a trimmed journal
				}
				// Every fourth kill is timed from the process's birth and so mostly falls
				// into the start, the others from the moment it serves.
				serving, wait := r.IntN(4) != 0 || round < 4, time.Duration(r.IntN(size.serve))*time.Millisecond
				if !serving {
					wait = time.Duration(100+r.IntN(500)) * time.Millisecond
				}
				raw, err := json.Marshal(soakRun{Config: c, Seed: seed<<8 | uint64(round), Slow: r.IntN(2) == 0})
				if err != nil {
					t.Fatal(err)
				}
				cmd := exec.Command(os.Args[0], "-test.run=^TestRC5ReviewSoakChild$", "-test.count=1")
				cmd.Env = append(os.Environ(), soakEnv+"="+string(raw))
				name := filepath.Join(t.TempDir(), "out")
				out, err := os.Create(name)
				if err != nil {
					t.Fatal(err)
				}
				cmd.Stdout, cmd.Stderr = out, out
				if err := cmd.Start(); err != nil {
					t.Fatal(err)
				}
				said := func() []byte {
					raw, err := os.ReadFile(name)
					if err != nil {
						t.Fatal(err)
					}
					return raw
				}
				for end := time.Now().Add(30 * time.Second); serving && time.Now().Before(end) && !bytes.Contains(said(), []byte("started ")) && !bytes.Contains(said(), []byte("refused ")); {
					time.Sleep(5 * time.Millisecond)
				}
				time.Sleep(wait)
				_ = cmd.Process.Signal(syscall.SIGKILL)
				_ = cmd.Wait()
				_ = out.Close()
				started, before := false, repaired
				for lines := bufio.NewScanner(bytes.NewReader(said())); lines.Scan(); {
					line := lines.Text()
					var n uint64
					switch {
					case strings.HasPrefix(line, "refused "):
						if strings.Contains(line, fsservice.TailRunbook) {
							repairSoak(t, config)
							repaired++
							continue
						}
						t.Fatalf("round %d, trim=%v, %d acknowledged: %s", round, c.Trim, acked, line)
					case strings.HasPrefix(line, "started "):
						started = true
						_, _ = fmt.Sscanf(line, "started %d", &n)
						if n != acked && n != acked+1 {
							t.Fatalf("round %d, trim=%v: served %d, acknowledged %d", round, c.Trim, n, acked)
						}
						acked = n
						if strings.Contains(line, "reuse:true trim:false") {
							kept++
						}
					case strings.HasPrefix(line, "answer "):
						answers[line]++
					case strings.HasPrefix(line, "acknowledged "):
						_, _ = fmt.Sscanf(line, "acknowledged %d", &acked)
					}
				}
				if !started && repaired == before {
					inStart++
				}
			}
			for _, on := range []bool{false, true} {
				c.Trim = on
				l, err := openSoak(t, c)
				for end := time.Now().Add(5 * time.Second); errors.Is(err, unix.EWOULDBLOCK) && time.Now().Before(end); {
					time.Sleep(5 * time.Millisecond)
					l, err = openSoak(t, c)
				}
				if err != nil && strings.Contains(err.Error(), fsservice.TailRunbook) {
					repairSoak(t, config)
					repaired++
					l, err = openSoak(t, c)
				}
				if err != nil {
					t.Fatalf("the last start, trim=%v: %v", on, err)
				}
				if got := readNumber(t, l, numbered(t, l, false)); got != acked && got != acked+1 {
					t.Fatalf("the last start, trim=%v: %d, acknowledged %d", on, got, acked)
				}
				closeTrimVolume(t, l)
			}
			t.Logf("%d writes, %d kills in the start, %d starts with the key off over a trimmed journal, %d half frames repaired, answers %v", acked, inStart, kept, repaired, answers)
		})
	}
}
