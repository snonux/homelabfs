// Package writeout writes the files of a volume, as a snapshot set has them, into a plain directory (task nv3;
// docs/spec/Backup-policy/07-recovery-bundle.md). It needs no daemon, no etcd and no node of the volume, so it is what is left when all of them are lost.
// The directory is a copy for people: no daemon takes it for a replica.
package writeout

import (
	"bytes"
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"math"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"time"
	"unicode/utf8"

	"golang.org/x/sys/unix"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/storage"
)

// Line is one name of the volume. Its fields are what the volume has, also where the directory has something else (Summary.Owners).
// A name or a target that is no UTF-8 is in the field for bytes, which JSON has as base64.
type Line struct {
	Path        string `json:"path,omitempty"`
	PathBytes   []byte `json:"path_bytes,omitempty"`
	Kind        string `json:"kind"` // file, directory or symlink
	Mode        string `json:"mode"` // octal, with the special bits
	UID         uint32 `json:"uid"`
	GID         uint32 `json:"gid"`
	Modified    string `json:"modified"`
	Size        int64  `json:"size"`
	SHA256      string `json:"sha256,omitempty"`  // of a file, as sha256sum has it
	SameAs      string `json:"same_as,omitempty"` // the path of an earlier line that is the same file
	SameAsBytes []byte `json:"same_as_bytes,omitempty"`
	Target      string `json:"target,omitempty"` // of a symlink
	TargetBytes []byte `json:"target_bytes,omitempty"`

	Differs        string `json:"differs,omitempty"`    // why the directory cannot have this name, link or owner as the volume has it
	WrittenAs      string `json:"written_as,omitempty"` // where it is instead, also for what is below a directory that got another name
	WrittenAsBytes []byte `json:"written_as_bytes,omitempty"`
}

// Summary says what was written.
type Summary struct {
	Files       int   `json:"files"` // hard links count once
	Directories int   `json:"directories"`
	Symlinks    int   `json:"symlinks"`
	Links       int   `json:"more_names"` // of a file that has a name already
	Bytes       int64 `json:"bytes"`
	Unnamed     int   `json:"open_without_a_name"` // files that somebody had open and removed. They are left out
	Owners      bool  `json:"owners_set"`          // without them everything belongs to the caller, and no special bit is set
	Differs     int   `json:"differs"`             // names that the directory cannot have as the volume has them (Line.Differs)
}

type writer struct {
	ctx      context.Context
	root     *os.Root
	owners   bool
	objects  map[fsapi.ObjectID]storage.Object
	children map[fsapi.ObjectID][]storage.Entry
	data     map[fsapi.ObjectID][]byte
	at       map[fsapi.ObjectID]string // the path in the directory of what was reached first
	named    map[fsapi.ObjectID]string // and its path in the volume
	ends     []string                  // directories, each before what is in it
	lines    bytes.Buffer
	sum      Summary
	other    int             // how many other names were tried
	theirs   map[string]bool // names of the volume that look like ours
}

// Write makes dir, which must not be there, and writes the files of s below it. It gives a line of JSON for each name, in the order of a walk by name,
// also with an error, if all contents are there and only an owner, a mode or a time could not be set.
// What it wrote it reads back. With owners it sets the owners and the special bits too, which needs root.
//
// A volume can have what the file system of dir refuses: a link to a text of 4,096 bytes, two names that are one there. This may be the only way back to
// the files, so none of that ends it. What cannot have its name gets another one beside it, what cannot be a link is only in the listing, and
// Summary.Differs counts them.
func Write(ctx context.Context, s storage.Snapshot, dir string, owners bool) (listing []byte, _ Summary, retErr error) {
	w, err := index(ctx, s, owners)
	if err != nil {
		return nil, Summary{}, err
	}
	if err := os.Mkdir(dir, 0o700); err != nil {
		return nil, Summary{}, err
	}
	if w.root, err = os.OpenRoot(dir); err != nil {
		return nil, Summary{}, err
	}
	defer func() { retErr = errors.Join(retErr, w.root.Close()) }()
	if err := w.directory(".", ".", w.objects[s.Image.Root], ""); err != nil {
		return nil, Summary{}, err
	}
	for id, o := range w.objects {
		if _, ok := w.named[id]; ok {
			continue
		}
		if o.Attr.Nlink != 0 {
			return nil, Summary{}, fmt.Errorf("%w: object %v has %d names, and no directory has one", fsapi.Stale, id, o.Attr.Nlink)
		}
		w.sum.Unnamed++
	}
	if err := w.readBack(); err != nil {
		return nil, Summary{}, err
	}
	if err := w.finish(); err != nil { // the contents are there, and the listing has the rest
		return w.lines.Bytes(), w.sum, err
	}
	return w.lines.Bytes(), w.sum, syncDir(filepath.Dir(dir))
}

func index(ctx context.Context, s storage.Snapshot, owners bool) (*writer, error) {
	w := &writer{ctx: ctx, owners: owners, objects: map[fsapi.ObjectID]storage.Object{}, children: map[fsapi.ObjectID][]storage.Entry{}, data: map[fsapi.ObjectID][]byte{}, at: map[fsapi.ObjectID]string{}, named: map[fsapi.ObjectID]string{}, theirs: map[string]bool{}}
	w.sum.Owners = owners
	if len(s.Data) != len(s.Image.Payloads) {
		return nil, fmt.Errorf("%w: %d contents for %d files", fsapi.Invalid, len(s.Data), len(s.Image.Payloads))
	}
	for _, o := range s.Image.Objects {
		w.objects[o.Attr.Object] = o
	}
	for _, e := range s.Image.Entries {
		if e.Target != nil {
			w.theirs[e.Name] = strings.HasPrefix(e.Name, otherName)
			w.children[e.Parent] = append(w.children[e.Parent], e)
		}
	}
	for _, all := range w.children {
		slices.SortFunc(all, func(a, b storage.Entry) int { return cmp.Compare(a.Name, b.Name) })
		for i := range all[1:] {
			if all[i].Name == all[i+1].Name {
				return nil, fmt.Errorf("%w: %q is twice in one directory", fsapi.Stale, all[i].Name)
			}
		}
	}
	for i, p := range s.Image.Payloads {
		if int64(len(s.Data[i])) != p.Size || storage.PayloadDigest(s.Data[i]) != p.SHA256 {
			return nil, fmt.Errorf("%w: the content of %v is not what the volume says", fsapi.Stale, p.Object)
		}
		w.data[p.Object] = s.Data[i]
	}
	if w.objects[s.Image.Root].Attr.Kind != fsapi.Directory {
		return nil, fmt.Errorf("%w: the volume has no root", fsapi.Invalid)
	}
	return w, nil
}

// directory writes what o has below the directory at, which is there. The volume calls it name.
func (w *writer) directory(at, name string, o storage.Object, differs string) error {
	if first, ok := w.named[o.Attr.Object]; ok {
		return fmt.Errorf("%w: %q and %q are one directory", fsapi.Stale, first, name)
	}
	w.at[o.Attr.Object], w.named[o.Attr.Object] = at, name
	w.ends = append(w.ends, at)
	w.sum.Directories++
	if err := w.line(at, name, o, differs, nil); err != nil {
		return err
	}
	for _, e := range w.children[o.Attr.Object] {
		if err := w.ctx.Err(); err != nil {
			return err
		}
		if e.Name == "" || e.Name == "." || e.Name == ".." || strings.ContainsAny(e.Name, "/\x00") {
			return fmt.Errorf("%w: a file is called %q", fsapi.Invalid, e.Name)
		}
		child, ok := w.objects[*e.Target]
		if !ok {
			return fmt.Errorf("%w: %q names an object of elsewhere", fsapi.Stale, path.Join(name, e.Name))
		}
		if err := w.entry(at, path.Join(name, e.Name), e.Name, child); err != nil {
			return err
		}
	}
	return nil
}

// refusals are what a file system says to a name or a link that it cannot have. Exist is one of them: every name is new here, so there it is the same
// as another one.
var refusals = []error{syscall.ENAMETOOLONG, syscall.EINVAL, syscall.EILSEQ, syscall.EMLINK, syscall.EOPNOTSUPP, syscall.EPERM, fs.ErrExist}

func refused(err error) bool {
	return slices.ContainsFunc(refusals, func(is error) bool { return errors.Is(err, is) })
}

// makes calls create for the name in the directory in, or for another name there if that one is refused. It gives the path, and why it is another one.
func (w *writer) makes(in, name string, create func(at string) error) (at, differs string, err error) {
	at = path.Join(in, name)
	if err = create(at); err == nil || !refused(err) {
		return at, "", err
	}
	why := err.Error()
	if no := syscall.Errno(0); errors.As(err, &no) {
		why = no.Error() // without the text that was refused
	}
	for range maxOther {
		w.other++
		other := fmt.Sprintf("%s%d", otherName, w.other)
		if w.theirs[other] {
			continue
		}
		at = path.Join(in, other)
		if err = create(at); !errors.Is(err, fs.ErrExist) {
			break
		}
	}
	return at, why, err
}

const (
	otherName = "hfs-other-name-"
	maxOther  = 1000 // names that look like ours and are taken, one after the other
)

func (w *writer) entry(in, name, last string, o storage.Object) error {
	id := o.Attr.Object
	switch o.Attr.Kind {
	case fsapi.Directory:
		at, differs, err := w.makes(in, last, func(at string) error { return w.root.Mkdir(at, 0o700) })
		if err != nil {
			return err
		}
		return w.directory(at, name, o, differs)
	case fsapi.Symlink, fsapi.Regular:
	default:
		return fmt.Errorf("%w: %q is of kind %d", fsapi.Unsupported, name, o.Attr.Kind)
	}
	if first, ok := w.named[id]; ok {
		w.sum.Links++
		at, differs := "", "the file that it is one with could not be made"
		if w.at[id] != "" {
			var err error
			if at, differs, err = w.makes(in, last, func(at string) error { return w.root.Link(w.at[id], at) }); err != nil {
				if !refused(err) {
					return err
				}
				at = ""
			}
		}
		return w.line(at, name, o, differs, func(l *Line) { l.SameAs, l.SameAsBytes = text(first) })
	}
	w.named[id] = name
	if o.Attr.Kind == fsapi.Symlink {
		w.sum.Symlinks++
		at, differs, err := w.makes(in, last, func(at string) error { return w.root.Symlink(string(o.Text), at) })
		if err != nil {
			if !refused(err) {
				return err
			}
			at = "" // it is the text that is refused, and the listing has it
		}
		w.at[id] = at
		return w.line(at, name, o, differs, func(l *Line) { l.Target, l.TargetBytes = text(string(o.Text)) })
	}
	data, ok := w.data[id]
	if !ok || int64(len(data)) != o.Attr.Size {
		return fmt.Errorf("%w: %q has %d bytes, and there are %d", fsapi.Stale, name, o.Attr.Size, len(data))
	}
	w.sum.Files++
	w.sum.Bytes += o.Attr.Size
	at, differs, err := w.makes(in, last, func(at string) error { return w.file(at, os.O_CREATE|os.O_EXCL, nil) })
	if err == nil {
		err = w.file(at, 0, data)
	}
	if err != nil {
		return err
	}
	w.at[id] = at
	return w.line(at, name, o, differs, func(l *Line) { l.SHA256 = hexSum(data) })
}

func (w *writer) file(name string, flags int, data []byte) error {
	f, err := w.root.OpenFile(name, os.O_WRONLY|flags, 0o600)
	if err != nil {
		return err
	}
	_, err = f.Write(data)
	return errors.Join(err, f.Close())
}

// line writes down name, which is at in the directory, or nowhere if at is empty.
func (w *writer) line(at, name string, o storage.Object, differs string, more func(*Line)) error {
	a := o.Attr
	l := Line{Kind: map[fsapi.Kind]string{fsapi.Regular: "file", fsapi.Directory: "directory", fsapi.Symlink: "symlink"}[a.Kind], Mode: fmt.Sprintf("%04o", a.Mode), UID: a.UID, GID: a.GID,
		Modified: modified(a).Format(time.RFC3339Nano), Size: a.Size}
	l.Path, l.PathBytes = text(name)
	if l.Differs = differs; w.owners && (a.UID == nobody || a.GID == nobody) {
		l.Differs = strings.TrimPrefix(differs+"; no file can belong to that number, so its owner and special bits are not set", "; ")
	}
	if l.Differs != "" {
		w.sum.Differs++
	}
	if at != name {
		l.WrittenAs, l.WrittenAsBytes = text(at)
	}
	if more != nil {
		more(&l)
	}
	raw, err := json.Marshal(l)
	w.lines.Write(append(raw, '\n'))
	return err
}

// nobody is no number of a user or a group: chown takes it for "leave it as it is", which here is root.
const nobody = math.MaxUint32

func text(s string) (string, []byte) {
	if utf8.ValidString(s) {
		return s, nil
	}
	return "", []byte(s)
}

func modified(a fsapi.Attr) time.Time {
	return time.Unix(a.Mtime.Seconds, int64(a.Mtime.Nanoseconds)).UTC()
}

// readBack compares each file with the volume, before a mode can forbid it.
func (w *writer) readBack() error {
	for id, name := range w.at {
		if w.objects[id].Attr.Kind != fsapi.Regular {
			continue
		}
		f, err := w.root.Open(name)
		if err != nil {
			return err
		}
		h := sha256.New()
		_, err = io.Copy(h, f)
		if err = errors.Join(err, w.ctx.Err(), f.Close()); err != nil {
			return err
		}
		if want := sha256.Sum256(w.data[id]); !bytes.Equal(h.Sum(nil), want[:]) {
			return fmt.Errorf("%w: %q reads back as something else", fsapi.IO, name)
		}
	}
	return nil
}

// finish sets times, owners and modes and makes all of it durable: the files first, then each directory behind what is in it.
func (w *writer) finish() error {
	for id, name := range w.at {
		switch a := w.objects[id].Attr; a.Kind {
		case fsapi.Regular:
			if err := w.dress(name, a); err != nil {
				return err
			}
		case fsapi.Symlink:
			if err := w.link(name, a); err != nil {
				return err
			}
		}
	}
	of := map[string]fsapi.Attr{}
	for id, name := range w.at {
		of[name] = w.objects[id].Attr
	}
	for _, name := range slices.Backward(w.ends) {
		if err := w.dress(name, of[name]); err != nil {
			return err
		}
	}
	return nil
}

// link sets what a link has of its own. Its mode is what the system makes it, as only some can change that.
func (w *writer) link(name string, a fsapi.Attr) error {
	if name == "" {
		return nil // it is only in the listing
	}
	if w.owners && a.UID != nobody && a.GID != nobody {
		if err := given(w.root.Lchown(name, int(a.UID), int(a.GID))); err != nil {
			return err
		}
	}
	in, err := w.root.Open(path.Dir(name))
	if err != nil {
		return err
	}
	at, err := unix.TimeToTimespec(modified(a))
	if err == nil {
		err = unix.UtimesNanoAt(int(in.Fd()), path.Base(name), []unix.Timespec{at, at}, unix.AT_SYMLINK_NOFOLLOW)
	}
	if err = errors.Join(err, in.Close()); err != nil {
		return fmt.Errorf("the time of %q: %w", name, err)
	}
	return nil
}

func given(err error) error {
	if err != nil {
		return fmt.Errorf("the owner cannot be set here, it may work without that: %w", err)
	}
	return nil
}

// dress works on the open file, as a directory of mode 0 cannot be opened behind it.
func (w *writer) dress(name string, a fsapi.Attr) error {
	f, err := w.root.Open(name)
	if err != nil {
		return err
	}
	mode := os.FileMode(a.Mode & 0o777)
	if w.owners && a.UID != nobody && a.GID != nobody {
		err = given(f.Chown(int(a.UID), int(a.GID))) // first, as it clears special bits
		for bit, is := range map[uint16]os.FileMode{0o4000: os.ModeSetuid, 0o2000: os.ModeSetgid, 0o1000: os.ModeSticky} {
			if a.Mode&bit != 0 {
				mode |= is
			}
		}
	}
	at := modified(a)
	if err == nil {
		err = w.root.Chtimes(name, at, at)
	}
	if err == nil && name != "." { // the top stays private to the caller; its line says what it was
		err = f.Chmod(mode)
	}
	if err == nil {
		err = f.Sync()
	}
	if err = errors.Join(err, f.Close()); err != nil {
		return fmt.Errorf("%q: %w", name, err)
	}
	return nil
}

func hexSum(b []byte) string {
	h := sha256.Sum256(b)
	return hex.EncodeToString(h[:])
}

func syncDir(name string) error {
	d, err := os.Open(name)
	if err != nil {
		return err
	}
	return errors.Join(d.Sync(), d.Close())
}
