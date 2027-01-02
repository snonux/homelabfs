package daemoncli

import (
	"bytes"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"

	"git.buetow.org/homelabfs/internal/admin"
	"git.buetow.org/homelabfs/internal/fsapi"
)

// commands runs "homelabfs transaction" with the configuration of daemon m. The error is that of the command.
func (s *txnCluster) commands(m int, number uint64, words ...string) (admin.Transaction, error) {
	s.t.Helper()
	var out bytes.Buffer
	args := append([]string{"transaction", "--config", configName(s.configs[m]), "--volume", s.configs[m].VolumeID, "--number", strconv.FormatUint(number, 10)}, slices.Concat(s.generation, words)...)
	err := Run(s.t.Context(), args, &out, io.Discard)
	var got admin.Transaction
	if out.Len() > 0 {
		if err := json.Unmarshal(out.Bytes(), &got); err != nil {
			s.t.Fatal(out.String(), err)
		}
	}
	return got, err
}

// did wants this state and reason of the command. A command that asks for a change is an error unless the change is there.
func (s *txnCluster) did(m int, state, reason string, number uint64, words ...string) admin.Transaction {
	s.t.Helper()
	got, err := s.commands(m, number, words...)
	fine := state == admin.TransactionCommitted || words[0] == "status" || words[0] == "cancel" || words[0] == "retire" && state == admin.TransactionRetired
	if got.State != state || got.Reason != reason || got.Number != number || (err == nil) != fine {
		s.t.Fatalf("transaction %d %v: %+v, %v; want %q %q", number, words, got, err, state, reason)
	}
	return got
}

// The command at A renames and links between the writes of B and C. The same command again changes nothing and says the same, another one with
// the number is refused, and a number that was given up says nothing any more.
func TestTheTransactionCommand(t *testing.T) {
	s := newTxnCluster(t)
	s.run(txnServeOptions())
	s.file(1, "a", "of B")
	s.file(2, "b", "of C")

	s.did(0, admin.TransactionRefused, "never_asked", 1, "status")
	first := s.did(0, admin.TransactionCommitted, "", 1, "rename", "/a", "/c")
	s.shows(2, "c", "of B")
	if found := s.must(2, fsapi.Command{Operation: fsapi.Lookup, Unreferenced: true, Parent: s.root(2), Name: "c"}).Attr; first.Object != found.Object.Allocation.String() || !first.Claimed {
		t.Fatalf("%+v moved %v", first, found.Object)
	}
	for _, words := range [][]string{{"rename", "/a", "/c"}, {"status"}, {"cancel"}} {
		if again := s.did(0, admin.TransactionCommitted, "", 1, words...); again != first {
			t.Fatalf("%v: %+v, and it was %+v", words, again, first)
		}
	}
	s.did(0, admin.TransactionRefused, "number_taken", 1, "rename", "/b", "/c")
	s.did(0, admin.TransactionRefused, "exists", 2, "rename", "/b", "/c")
	s.did(0, admin.TransactionRefused, "exists", 2, "status")
	s.did(0, admin.TransactionRefused, "not_found", 3, "rename", "/nothing", "/d")
	s.did(0, admin.TransactionCommitted, "", 4, "link", "/b", "/also b")
	s.shows(1, "also b", "of C")
	s.did(0, admin.TransactionCommitted, "", 5, "rename", "--replace", "/b", "/c")
	s.shows(1, "c", "of C")
	s.file(1, "a", "new") // the first command again must not move this one
	s.did(0, admin.TransactionCommitted, "", 1, "rename", "/a", "/c")
	s.shows(2, "a", "new")

	if got := s.did(0, admin.TransactionRetired, "", 4, "retire"); got.RetiredThrough != 4 {
		t.Fatalf("%+v", got)
	}
	s.did(0, admin.TransactionRetired, "", 1, "status")
	s.did(0, admin.TransactionRetired, "", 1, "rename", "/a", "/c")
	s.did(0, admin.TransactionCommitted, "", 5, "status")
	s.shows(2, "a", "new")

	if got, err := s.commands(1, 6, "rename", "/a", "/d"); err == nil || !strings.Contains(err.Error(), "run the command at the node that is A") {
		t.Fatalf("at B: %+v, %v", got, err)
	}
	log, err := os.ReadFile(filepath.Join(s.configs[0].ControlDir, serveAdminAudit))
	if err != nil {
		t.Fatal(err)
	}
	for _, line := range []string{`"outcome":"applied"`, `"transaction":{"number":5,"do":"rename","from":"/b","to":"/c","replace":true,"state":"committed"}`} {
		if !strings.Contains(string(log), line) {
			t.Errorf("the audit log lacks %s:\n%s", line, log)
		}
	}
	s.stop()
}

// What the command refuses before it asks anybody.
func TestTransactionCommandRefuses(t *testing.T) {
	s := newTxnCluster(t)
	c := s.configs[0]
	name := configName(c)
	base := []string{"transaction", "--config", name, "--volume", c.VolumeID}
	for want, words := range map[string][]string{
		"--number N":                    {"rename", "/a", "/b"},
		"and then rename":               {"--number", "1"},
		"is not rename":                 {"--number", "1", "move", "/a", "/b"},
		"takes 2 paths, not 1":          {"--number", "1", "rename", "/a"},
		"takes 0 paths, not 1":          {"--number", "1", "status", "/a"},
		"no path from the root":         {"--number", "1", "rename", "a", "/b"},
		"flag provided but not defined": {"--number", "1", "link", "--replace", "/a", "/b"},
	} {
		if err := Run(t.Context(), append(base[:len(base):len(base)], words...), io.Discard, io.Discard); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%v: %v, want %q", words, err, want)
		}
	}
	c.AllOriginAdmin = false
	if err := checkTransactionTarget(c, c.VolumeID); err == nil || !strings.Contains(err.Error(), "all_origin_admin") {
		t.Error(err)
	}
	c.AllOriginAdmin = true
	if err := checkTransactionTarget(c, c.VolumeID); err != nil {
		t.Error(err)
	}
	if err := checkTransactionTarget(c, uuidN(9).String()); err == nil || !strings.Contains(err.Error(), "is not the one of this configuration") {
		t.Error(err)
	}
	c.AllOriginTransactions = false
	if err := checkTransactionTarget(c, c.VolumeID); err == nil || !strings.Contains(err.Error(), "all_origin_transactions") {
		t.Error(err)
	}
}
