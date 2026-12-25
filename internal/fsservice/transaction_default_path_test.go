package fsservice

import (
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"git.buetow.org/homelabfs/internal/txconformance"
)

// Default-path proof: no program and no other package builds a transaction
// service or reserves a view for one, so there is no key to leave off. The
// slice that wires it replaces this test with one of the off-by-default key.
func TestNoProductionPathBuildsATransactionService(t *testing.T) {
	root := filepath.Join("..", "..")
	files := 0
	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() && path != root && strings.HasPrefix(d.Name(), ".") {
			return filepath.SkipDir
		}
		if !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
			return nil
		}
		files++
		if strings.Contains(filepath.ToSlash(path), "/internal/replication/simtest/") {
			return nil // the simulator, which no program imports
		}
		rel, err := filepath.Rel(root, path)
		if err != nil {
			return err
		}
		source, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		for word, owner := range map[string]string{
			"NewTransactionService(":    "internal/fsservice/transaction_service.go",
			"ResumeTransactionService(": "internal/fsservice/transaction_recovery.go",
			".ReserveTransaction(":      "internal/fsservice/transaction_planner.go",
			"origintxn.NewSequencer":    "internal/fsservice/transaction_service.go",
			"origintxn.NewSuccessor":    "internal/fsservice/transaction_recovery.go",
		} {
			if (word == "NewTransactionService(" || word == "ResumeTransactionService(") && filepath.ToSlash(rel) == "internal/normalnode/run_service.go" {
				continue // behind RoleConfig.runs, which only tests set (TestNoProductionPathAllowsRuns)
			}
			if strings.Contains(string(source), word) && filepath.ToSlash(rel) != owner {
				t.Errorf("%s uses %s", rel, word)
			}
		}
		return nil
	})
	if err != nil || files < 100 {
		t.Fatalf("scanned %d files: %v", files, err)
	}
}

// startedHere returns the stacks of the living goroutines that the calling one has
// started, by number. The count of the whole process is no proof beside other tests: one
// of an earlier test may start or end just then.
func startedHere() map[string]string {
	buf := make([]byte, 1<<20)
	n := runtime.Stack(buf, true)
	for ; n == len(buf); n = runtime.Stack(buf, true) {
		buf = make([]byte, 2*len(buf))
	}
	number := func(stack string) string {
		id, _, _ := strings.Cut(strings.TrimPrefix(stack, "goroutine "), " ")
		return id
	}
	all, started := strings.Split(strings.TrimSpace(string(buf[:n])), "\n\n"), map[string]string{}
	for _, stack := range all[1:] { // the first is the calling one
		if strings.Contains(stack+"\n", " in goroutine "+number(all[0])+"\n") {
			started[number(stack)] = stack
		}
	}
	return started
}

// TestStartedHere: it sees what this goroutine started, and nothing that another did.
func TestStartedHere(t *testing.T) {
	before, stop, ended := startedHere(), make(chan struct{}), make(chan struct{})
	other := make(chan struct{})
	go func() { // stays until the end, and starts one more
		defer close(ended)
		go func() { close(other); <-stop }()
		<-stop
	}()
	<-other
	fresh := startedHere()
	for id := range before {
		delete(fresh, id)
	}
	if len(fresh) != 1 {
		t.Errorf("%d goroutines, want the one started here: %v", len(fresh), fresh)
	}
	close(stop)
	<-ended
}

// Construction alone starts no goroutine and writes nothing.
func TestNewTransactionServiceStartsNothing(t *testing.T) {
	built := false
	_, _ = newTxHarness(t, txconformance.DefaultFixture(), nil, func(c *TransactionConfig) {
		before := startedHere()
		s, err := NewTransactionService(*c)
		if err != nil {
			t.Fatal(err)
		}
		log := c.Log.(*txLog)
		for id, stack := range startedHere() {
			if _, old := before[id]; !old {
				t.Fatalf("it started a goroutine:\n%s", stack)
			}
		}
		if log.syncs != 0 || len(log.volatile) != 0 {
			t.Fatalf("%d syncs, %d records", log.syncs, len(log.volatile))
		}
		s.Close()
		built = true
	})
	if !built {
		t.Fatal("no config")
	}
}
