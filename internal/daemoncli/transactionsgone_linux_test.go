package daemoncli

import (
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"testing"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/transport"
)

// C is cut off right behind the answer to a write of its own. Its last frames are on its own disk and in A's memory alone then, and each start of A
// and B needs them. A puts them on its disk and passes them on to B, so the volume takes far more changes than a view has room for. Then C is back.
func TestTransactionsBehindTheLastWriteOfC(t *testing.T) {
	s := newTxnCluster(t)
	mark := filepath.Join(t.TempDir(), "cut")
	o := txnServeOptions()
	o.network = func(c Config, below transport.Network) transport.Network {
		if c.NodeID == s.configs[2].NodeID {
			return cutNet{below, mark}
		}
		return below
	}
	s.run(o)
	s.register()
	file := s.must(2, createCommand(s.root(2), "one")).Attr.Object
	write := func(m int, data string) error {
		_, err := s.call(m, clientRoot, fsapi.Command{Operation: fsapi.Write, Object: file, Data: []byte(data)})
		if err != nil && !errors.Is(err, fsapi.Unavailable) && !inDoubt(err) {
			t.Fatalf("%q at daemon %d: %v", data, m, err)
		}
		return err
	}
	for n := range 20 {
		s.await("a write of C", func() bool { return write(2, "C"+strconv.Itoa(n)) == nil })
	}
	if err := os.WriteFile(mark, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	s.shows(1, "one", "C19")
	name := "one"
	for n := range 3 * int(serveViewLimits.Claims) {
		if n%8 == 0 {
			to := "n" + strconv.Itoa(n)
			if out := s.rename(name, to); out.State != fsapi.Committed {
				t.Fatalf("change %d without C: %+v", n, out)
			}
			name = to
			continue
		}
		s.await("room for change "+strconv.Itoa(n), func() bool { return write(1, strconv.Itoa(n)) == nil })
	}
	if err := os.Remove(mark); err != nil {
		t.Fatal(err)
	}
	s.await("a write of C that is back", func() bool { return write(2, "again") == nil })
	s.shows(1, name, "again")
	s.stop()
}
