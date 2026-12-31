package writeout

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/storage"
)

// volume makes a snapshot by hand: object 1 is the root.
type volume struct{ storage.Snapshot }

func id(n byte) fsapi.ObjectID {
	return fsapi.ObjectID{Home: fsapi.UUID{1}, Allocation: fsapi.UUID{n}}
}

func newVolume() *volume {
	v := &volume{}
	v.Image.Root = id(1)
	v.object(1, fsapi.Directory, 0o755, 2, "")
	return v
}

func (v *volume) object(n byte, k fsapi.Kind, mode uint16, names uint64, content string) {
	o := storage.Object{Attr: fsapi.Attr{Object: id(n), Kind: k, Mode: mode, UID: 1000 + uint32(n), GID: 2000, Nlink: names, Revision: 1, Size: int64(len(content)), Mtime: fsapi.Timestamp{Seconds: 1e9 + int64(n), Nanoseconds: 5000}}}
	switch k {
	case fsapi.Symlink:
		o.Text = []byte(content)
	case fsapi.Regular:
		v.Image.Payloads = append(v.Image.Payloads, storage.Payload{Object: id(n), Size: int64(len(content)), SHA256: storage.PayloadDigest([]byte(content))})
		v.Data = append(v.Data, []byte(content))
	}
	v.Image.Objects = append(v.Image.Objects, o)
}

func (v *volume) name(parent byte, name string, n byte) {
	target := id(n)
	v.Image.Entries = append(v.Image.Entries, storage.Entry{Parent: id(parent), Name: name, Target: &target, Revision: 1})
}

// Everything that a volume can have comes out, with modes that would forbid the writing, and nothing leaves the directory.
func TestFilesComeOutAsTheyAre(t *testing.T) {
	v := newVolume()
	v.object(2, fsapi.Regular, 0o4755, 2, "hello")
	v.object(3, fsapi.Directory, 0o500, 2, "")
	v.object(4, fsapi.Regular, 0, 1, strings.Repeat("\x00", 100000)+"end")
	v.object(5, fsapi.Symlink, 0o777, 1, "../../../../etc/passwd")
	v.object(6, fsapi.Regular, 0o644, 0, "removed while open")
	v.object(7, fsapi.Directory, 0, 2, "")
	v.object(8, fsapi.Regular, 0o600, 1, "")
	v.name(1, "z", 2)
	v.name(1, "dir", 3)
	v.name(3, "same", 2)
	v.name(3, "no mode", 4)
	v.name(1, "link", 5)
	v.name(1, "bad\xff\nname", 8)
	v.name(3, "shut", 7)
	v.Image.Entries = append(v.Image.Entries, storage.Entry{Parent: id(1), Name: "gone", Revision: 3}) // what a removal leaves
	dir := filepath.Join(t.TempDir(), "out")
	t.Cleanup(func() { _ = os.Chmod(dir+"/dir", 0o700); _ = os.Chmod(dir+"/dir/shut", 0o700) })
	listing, sum, err := Write(t.Context(), v.Snapshot, dir, false)
	if err != nil {
		t.Fatal(err)
	}
	if want := (Summary{Files: 3, Directories: 3, Symlinks: 1, Links: 1, Bytes: 5 + 100003, Unnamed: 1}); sum != want {
		t.Errorf("%+v, not %+v", sum, want)
	}
	lines := map[string]Line{}
	for s := bufio.NewScanner(bytes.NewReader(listing)); s.Scan(); {
		var l Line
		if err := json.Unmarshal(s.Bytes(), &l); err != nil {
			t.Fatal(err)
		}
		lines[l.Path+string(l.PathBytes)] = l
	}
	if len(lines) != 8 {
		t.Fatalf("%d lines: %s", len(lines), listing)
	}
	for name, mode := range map[string]fs.FileMode{"z": 0o755, "dir": fs.ModeDir | 0o500, "dir/same": 0o755, "dir/no mode": 0, "dir/shut": fs.ModeDir, "bad\xff\nname": 0o600} {
		st, err := os.Lstat(filepath.Join(dir, name))
		if err != nil {
			t.Fatal(err)
		}
		l := lines[name]
		if st.Mode() != mode || st.ModTime().UTC().Format(time.RFC3339Nano) != l.Modified || !st.IsDir() && st.Size() != l.Size {
			t.Errorf("%q: %v %v %d, and the line says %+v", name, st.Mode(), st.ModTime(), st.Size(), l)
		}
	}
	if l := lines["z"]; l.Mode != "4755" || l.UID != 1002 || l.SameAs != "dir/same" {
		t.Errorf("the line loses what the directory cannot have: %+v", l)
	}
	if to, err := os.Readlink(filepath.Join(dir, "link")); err != nil || to != "../../../../etc/passwd" || lines["link"].Target != to {
		t.Errorf("%q %v", to, err)
	}
	if st, err := os.Lstat(filepath.Join(dir, "link")); err != nil || st.ModTime().UTC().Format(time.RFC3339Nano) != lines["link"].Modified {
		t.Errorf("the time of the link: %v %v", st.ModTime(), err)
	}
	a, err1 := os.Stat(filepath.Join(dir, "z"))
	b, err2 := os.Stat(filepath.Join(dir, "dir/same"))
	if err1 != nil || err2 != nil || !os.SameFile(a, b) {
		t.Errorf("one file became two: %v %v", err1, err2)
	}
	if _, _, err := Write(t.Context(), v.Snapshot, dir, false); !errors.Is(err, fs.ErrExist) {
		t.Errorf("it wrote into a directory that is there: %v", err)
	}
}

// What does not fit together is no volume, and names cannot lead out of the directory.
func TestWhatIsNoVolumeIsRefused(t *testing.T) {
	for what, change := range map[string]func(v *volume){
		"a name upwards":           func(v *volume) { v.name(1, "..", 2) },
		"a name with a slash":      func(v *volume) { v.name(1, "a/../../b", 2) },
		"an object of elsewhere":   func(v *volume) { v.name(1, "x", 77) },
		"a directory in itself":    func(v *volume) { v.name(3, "x", 3) },
		"another content":          func(v *volume) { v.Data[0] = []byte("HELLO") },
		"a file without content":   func(v *volume) { v.Image.Payloads, v.Data = nil, nil },
		"a file that nobody names": func(v *volume) { v.object(9, fsapi.Regular, 0o600, 1, "lost") },
		"a name twice":             func(v *volume) { v.name(1, "a", 3) },
		"no root":                  func(v *volume) { v.Image.Root = id(2) },
		"a size of another file":   func(v *volume) { v.Image.Objects[1].Attr.Size++ },
	} {
		v := newVolume()
		v.object(2, fsapi.Regular, 0o600, 1, "hello")
		v.object(3, fsapi.Directory, 0o700, 2, "")
		v.name(1, "a", 2)
		v.name(1, "d", 3)
		if _, _, err := Write(t.Context(), v.Snapshot, filepath.Join(t.TempDir(), "good"), false); err != nil {
			t.Fatal(err)
		}
		change(v)
		top := t.TempDir()
		if _, _, err := Write(t.Context(), v.Snapshot, filepath.Join(top, "out"), false); err == nil {
			t.Errorf("%s was written", what)
		}
		if left, err := os.ReadDir(top); err != nil || len(left) > 1 {
			t.Errorf("%s: %v %v", what, left, err)
		}
	}
}

// Root can have the owners and the special bits too.
func TestOwnersAreSetForRoot(t *testing.T) {
	if os.Geteuid() != 0 {
		t.Skip("only root can give a file away")
	}
	v := newVolume()
	v.object(2, fsapi.Regular, 0o6755, 1, "tool")
	v.object(3, fsapi.Directory, 0o1777, 2, "")
	v.object(4, fsapi.Symlink, 0o777, 1, "tool")
	v.name(1, "tool", 2)
	v.name(1, "tmp", 3)
	v.name(1, "link", 4)
	dir := filepath.Join(t.TempDir(), "out")
	if _, sum, err := Write(t.Context(), v.Snapshot, dir, true); err != nil || !sum.Owners {
		t.Fatal(sum, err)
	}
	for name, want := range map[string]struct {
		mode fs.FileMode
		uid  uint32
	}{"tool": {fs.ModeSetuid | fs.ModeSetgid | 0o755, 1002}, "tmp": {fs.ModeDir | fs.ModeSticky | 0o777, 1003}, "link": {fs.ModeSymlink | 0o777, 1004}} {
		st, err := os.Lstat(filepath.Join(dir, name))
		if err != nil {
			t.Fatal(err)
		}
		if of := st.Sys().(*syscall.Stat_t); st.Mode() != want.mode || of.Uid != want.uid || of.Gid != 2000 {
			t.Errorf("%s: %v of %d:%d", name, st.Mode(), of.Uid, of.Gid)
		}
	}
	if st, err := os.Stat(dir); err != nil || st.Mode().Perm() != 0o700 {
		t.Errorf("the top is open to others: %v %v", st.Mode(), err)
	}
}

// What the file system refuses ends nothing: the rest comes out, and the listing says what is another thing here.
func TestARefusedNameEndsNothing(t *testing.T) {
	long, far := strings.Repeat("n", 300), strings.Repeat("t", 4096)
	v := newVolume()
	v.object(2, fsapi.Regular, 0o4755, 2, "hello")
	v.object(3, fsapi.Directory, 0o750, 2, "")
	v.object(4, fsapi.Symlink, 0o777, 2, far)
	v.object(5, fsapi.Regular, 0o644, 1, "below")
	v.object(6, fsapi.Regular, 0o644, 1, "ours")
	v.object(7, fsapi.Directory, 0o700, 2, "")
	v.object(8, fsapi.Regular, 0o644, 1, "theirs")
	v.name(7, "hfs-other-name-3", 8) // no number of ours, wherever it is
	v.name(1, "a-link", 4)
	v.name(1, "b-link", 4)
	v.name(1, "zz", 7)
	v.name(1, "hfs-other-name-2", 6)
	v.name(1, long, 2)
	v.name(1, long+"d", 3)
	v.name(3, "in", 5)
	v.name(3, "same", 2)
	owners := os.Geteuid() == 0
	v.Image.Objects[1].Attr.UID = 1<<32 - 1
	dir := filepath.Join(t.TempDir(), "out")
	listing, sum, err := Write(t.Context(), v.Snapshot, dir, owners)
	if err != nil {
		t.Fatal(err)
	}
	want := Summary{Files: 4, Directories: 3, Symlinks: 1, Links: 2, Bytes: 20, Owners: owners, Differs: 4} // both links and both long names
	if owners {
		want.Differs++ // "same" has that owner too
	}
	if sum != want {
		t.Errorf("%+v, not %+v", sum, want)
	}
	read := map[string]string{}
	for s := bufio.NewScanner(bytes.NewReader(listing)); s.Scan(); {
		var l Line
		if err := json.Unmarshal(s.Bytes(), &l); err != nil {
			t.Fatal(err)
		}
		at := l.WrittenAs
		if at == "" {
			at = l.Path
		}
		switch {
		case l.Kind == "symlink":
			if l.Differs != syscall.ENAMETOOLONG.Error() && l.SameAs == "" || l.Differs == "" || l.WrittenAs != "" || l.SameAs == "" && l.Target != far {
				t.Errorf("%+v", l)
			}
		case l.Kind == "file":
			if strings.HasSuffix(l.WrittenAs, "name-2") || strings.HasSuffix(l.WrittenAs, "name-3") {
				t.Errorf("%.40q has a name of the volume: %s", l.Path, l.WrittenAs)
			}
			raw, err := os.ReadFile(filepath.Join(dir, at))
			if err != nil {
				t.Error(err)
			}
			read[l.Path] = string(raw)
		}
	}
	for name, content := range map[string]string{"hfs-other-name-2": "ours", long: "hello", long + "d/in": "below", long + "d/same": "hello"} {
		if read[name] != content {
			t.Errorf("%.40q has %q", name, read[name])
		}
	}
	if err := filepath.WalkDir(dir, func(name string, e fs.DirEntry, err error) error {
		if st, serr := e.Info(); serr != nil || st.Mode()&fs.ModeSetuid != 0 {
			t.Errorf("%s: %v %v", name, st.Mode(), serr)
		}
		return err
	}); err != nil {
		t.Error(err)
	}
}
