//go:build linux

package daemoncli

import (
	"errors"
	"io/fs"
	"os"
	"strings"
	"testing"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/normalnode"
)

// An attempt that ended before it was activated left its authority and its base at B and C. Behind the next takeover both daemons remove that base
// and keep the small authority, and what the present authority began with stays for the node that comes back (task ad5).
func TestTheDaemonsClearWhatAnEndedAttemptLeft(t *testing.T) {
	l := newWholeLab(t)
	left := l.auth
	left.ManifestVersion++
	hash := hashOfAuthority(t, left)
	raw, err := record.EncodeNormalAuthority(left)
	if err != nil {
		t.Fatal(err)
	}
	base := func(m int, h record.Hash) string { return l.configs[m].AllOriginAuthority + ".base-" + hexHash(h) }
	for _, m := range []int{1, 2} {
		if err := errors.Join(os.WriteFile(normalnode.SuccessorName(l.configs[m].AllOriginAuthority, hash), raw, 0o600), os.WriteFile(base(m, hash), []byte("a base"), 0o600)); err != nil {
			t.Fatal(err)
		}
	}
	second, _ := l.comesBack()
	for _, m := range []int{1, 2} {
		l.p.await("the base of the ended attempt to go", func() bool { _, err := os.Lstat(base(m, hash)); return errors.Is(err, fs.ErrNotExist) })
		for _, name := range []string{normalnode.SuccessorName(l.configs[m].AllOriginAuthority, hash), base(m, second)} {
			if _, err := os.Lstat(name); err != nil {
				t.Error(err)
			}
		}
		if !strings.Contains(l.logs[m].String(), "the bases of authorities that are over were removed") {
			t.Errorf("the log of daemon %d says nothing of it", m)
		}
	}
}
