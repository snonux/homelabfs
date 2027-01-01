package fsservice

import (
	"crypto/sha256"
	"testing"

	"git.buetow.org/homelabfs/internal/journal/record"
)

// The both-keys manifest of the build before (PR 191) is not known any more. Is a history made with it replayed as one without nameless end?
func TestReviewUnknownManifestIsNoOff(t *testing.T) {
	old := record.NormalAuthority{ManifestSHA256: sha256.Sum256([]byte("HOMELABFS-CLOSURE-SETTINGS/1\x00all_origin_nameless_end=true\ntransactions=true\n"))}
	for name, next := range map[string]record.NormalAuthority{"runs": {ManifestSHA256: record.RunsManifest()}, "both": {ManifestSHA256: record.RunsNamelessManifest()}} {
		in := TransactionRecovery{WithoutReceipts: true}
		in.Evidence.Predecessors, in.Evidence.Successor = []record.NormalAuthority{old}, next
		on, err := endsNameless(in)
		t.Logf("%s: keeps %t, ends %t, %v", name, record.KeepsSettings(next, old), on, err)
		if err == nil {
			t.Errorf("%s: a history with nameless end is replayed without it", name)
		}
	}
}
