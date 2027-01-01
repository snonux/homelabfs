package exclusion_test

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"golang.org/x/sys/unix"

	"git.buetow.org/homelabfs/internal/recovery/exclusion"
	"git.buetow.org/homelabfs/internal/recovery/exclusion/exclusiontest"

	"git.buetow.org/homelabfs/internal/fencebroker/codec"
)

func TestTheFileWithTheLaunchOfTheGuest(t *testing.T) {
	want := codec.Target{VM: exclusiontest.ID(1, 1), Launch: exclusiontest.Launch(id(nodeC), 3)}
	raw, err := exclusion.EncodeGuest(want)
	if err != nil {
		t.Fatal(err)
	}
	const golden = `{"version":1,"vm":"f0010000-0000-0000-0000-000000000001","node":"01000000-0000-0000-0000-000000000004","incarnation":"f0020000-0000-0000-0000-000000000003","launch":"f0030000-0000-0000-0000-000000000003"}` + "\n"
	if string(raw) != golden {
		t.Fatalf("%s", raw)
	}
	path := filepath.Join(t.TempDir(), "guest")
	put := func(text string, mode os.FileMode) {
		t.Helper()
		_ = os.Remove(path)
		if err := errors.Join(os.WriteFile(path, []byte(text), 0o600), os.Chmod(path, mode)); err != nil {
			t.Fatal(err)
		}
	}
	put(golden, 0o444)
	if got, err := exclusion.ReadGuest(path, id(nodeC)); err != nil || got != want {
		t.Fatal(got, err)
	}
	refused := func(what string) {
		t.Helper()
		if got, err := exclusion.ReadGuest(path, id(nodeC)); !errors.Is(err, exclusion.ErrGuestFile) || got != (codec.Target{}) {
			t.Errorf("%s: %+v, %v", what, got, err)
		}
	}
	for what, x := range map[string][2]string{
		"another node": {"000000000004", "000000000002"}, "a later version": {`"version":1`, `"version":2`}, "no version": {`"version":1,`, ``},
		"a field more": {`{`, `{"x":1,`}, "a field twice": {`{`, `{"version":1,`}, "a field less": {`"vm":"f0010000-0000-0000-0000-000000000001",`, ``},
		"no launch": {"f0030000-0000-0000-0000-000000000003", "00000000-0000-0000-0000-000000000000"}, "no UUID": {"f0020000-", "F0020000-"},
		"two of them": {"\n", golden}, "cut": {"}\n", ""}, "a name in another case": {`"vm"`, `"VM"`}, "too long": {"\n", strings.Repeat(" ", 2000)},
	} {
		put(strings.Replace(golden, x[0], x[1], 1), 0o400)
		refused(what)
	}
	put(golden, 0o622)
	refused("others can write it")
	if os.Geteuid() == 0 { // nobody else can give a file away
		put(golden, 0o400)
		if err := os.Chown(path, 65534, -1); err != nil {
			t.Fatal(err)
		}
		refused("it is somebody else's")
	}
	put(golden, 0o400)
	link := path + ".link"
	if err := errors.Join(os.Rename(path, path+".real"), os.Symlink(path+".real", link), os.Rename(link, path)); err != nil {
		t.Fatal(err)
	}
	refused("a link")
	if err := errors.Join(os.Remove(path), unix.Mkfifo(path, 0o600)); err != nil {
		t.Fatal(err)
	}
	refused("a pipe")
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	refused("it is not there")
	if _, err := exclusion.EncodeGuest(codec.Target{VM: want.VM}); !errors.Is(err, exclusion.ErrGuestFile) {
		t.Fatal(err)
	}
}
