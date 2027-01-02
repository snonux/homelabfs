package codec

import (
	"slices"
	"testing"
)

// A fourth node has a guest too. A fifth one has none, and the lab host does not have the fourth.
func TestAnAllowlistOfFourGuests(t *testing.T) {
	a := fixtureAllowlist()
	more := a.Targets[len(a.Targets)-1]
	for i := len(a.Targets); i < 4; i++ {
		next := more
		next.Name, next.VM[15], next.Node[15] = AllowedNames[i], byte(0xe0+i), byte(0xf0+i)
		a.Targets = append(slices.Clone(a.Targets), next)
	}
	raw, err := EncodeAllowlist(a)
	if err != nil {
		t.Fatal(err)
	}
	if got, err := DecodeAllowlist(raw); err != nil || len(got.Targets) != 4 || got.Targets[3].Name != "hfs-test3" {
		t.Fatal(got, err)
	}
	if slices.Contains(EnrolledNames, "hfs-test3") {
		t.Error("the guard of the lab host takes the guest of a fourth node")
	}
	more.Name, more.VM[15], more.Node[15] = "hfs-test4", 0xe9, 0xf9
	if _, err := EncodeAllowlist(Allowlist{HostKeySHA256: a.HostKeySHA256, Datastore: a.Datastore, Root: a.Root, AttestationKey: a.AttestationKey, Targets: append(slices.Clone(a.Targets), more)}); err == nil {
		t.Error("five guests")
	}
}
