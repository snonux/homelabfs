package smokeadapter

import (
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"syscall"

	"git.buetow.org/homelabfs/internal/admin"
	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/nfsfront/nfsdev"
)

// The fake owner's journal is a real one: what the probe left in the export of the test goes
// through the real service into a volume of nfsdev, "mirror", and the owner's directory gets
// the segments of that. Only the volume's UUID is the one of the fake daemon.

// client gives commands to a volume, as root.
type client struct {
	*nfsdev.Volume
	err error
}

func (c *client) do(cmd fsapi.Command) fsapi.Result {
	if c.err != nil {
		return fsapi.Result{}
	}
	cmd.Mount, cmd.DestinationMount = c.Info.Volume, fsapi.UUID{}
	if cmd.Operation == fsapi.RenameOp || cmd.Operation == fsapi.LinkOp {
		cmd.DestinationMount = c.Info.Volume
	}
	req := fsapi.NewRequest(fsapi.Cred{UID: uint32(os.Geteuid()), GID: uint32(os.Getegid())})
	if c.err = c.Service.Dispatch(context.Background(), req, cmd); c.err != nil {
		return fsapi.Result{}
	}
	r, err := req.Completion().Wait(context.Background())
	if c.err = err; err == nil && r.Code != fsapi.OK {
		c.err = fmt.Errorf("operation %d of %q: %v", cmd.Operation, cmd.Name, r.Code)
	}
	return r
}

// put makes one file, in more steps than it needs: too long, under another name, with a link.
func (c *client) put(dir fsapi.ObjectID, name string, data []byte, mode uint16, uid, gid uint32) {
	made := c.do(fsapi.Command{Operation: fsapi.Create, Parent: dir, Name: "tmp", Mode: 0o600, Flags: fsapi.OpenFlags{Access: fsapi.ReadWrite, Create: true, Exclusive: true}})
	if c.err != nil {
		return
	}
	id := made.Attr.Object
	long := append(append([]byte{}, data...), "more"...)
	for at := 0; at < len(long); at += 60 << 10 {
		c.do(fsapi.Command{Operation: fsapi.Write, Object: id, Handle: made.Handle, Generation: made.Generation, Offset: int64(at), Data: long[at:min(len(long), at+60<<10)]})
	}
	c.do(fsapi.Command{Operation: fsapi.Truncate, Object: id, Size: int64(len(data))})
	c.do(fsapi.Command{Operation: fsapi.LinkOp, Object: id, Destination: dir, NewName: "link"})
	c.do(fsapi.Command{Operation: fsapi.RenameOp, Parent: dir, Name: "tmp", Destination: dir, NewName: name})
	c.do(fsapi.Command{Operation: fsapi.Unlink, Parent: dir, Name: "link"})
	c.do(fsapi.Command{Operation: fsapi.Setattr, Object: id, Attributes: fsapi.Attributes{Mode: &mode, UID: &uid, GID: &gid}})
	c.do(fsapi.Command{Operation: fsapi.Release, Object: id, Handle: made.Handle, Generation: made.Generation})
}

// touchEarlier changes the mode of a file that is there already, and no name.
func (c *client) touchEarlier() {
	dir := c.do(fsapi.Command{Operation: fsapi.Lookup, Parent: c.Info.Root, Name: "hfs-smoke-run-L02"})
	file := c.do(fsapi.Command{Operation: fsapi.Lookup, Parent: dir.Attr.Object, Name: "payload"})
	mode := uint16(0o640)
	c.do(fsapi.Command{Operation: fsapi.Setattr, Object: file.Attr.Object, Attributes: fsapi.Attributes{Mode: &mode}})
}

// newMirror makes the mirror for a new volume. One of three nodes has a change from the start,
// as the real one: its first slot.
func newMirror(dir string, c fakeConfig) error {
	at := filepath.Join(dir, "mirror")
	if err := nfsdev.Init(context.Background(), at, 0o755); err != nil {
		return err
	}
	v, err := nfsdev.Open(context.Background(), at)
	if err != nil {
		return err
	}
	k := &client{Volume: v}
	if c.AllOrigin {
		mode := uint16(0o755)
		k.do(fsapi.Command{Operation: fsapi.Setattr, Object: v.Info.Root, Attributes: fsapi.Attributes{Mode: &mode}})
	}
	err = os.WriteFile(filepath.Join(dir, "root"), fmt.Append(nil, fileID(v.Info.Root)), 0o600)
	if err := errors.Join(k.err, err, v.Close()); err != nil {
		return err
	}
	return c.publish(dir)
}

// publish writes the mirror's journal where the volume's owner has its own.
func (c fakeConfig) publish(dir string) error {
	if c.AllOrigin {
		return publishFormed(dir, c)
	}
	return publishMirror(dir, c)
}

// mirror takes over the directories that are new in the export. A file "keeps" in dir holds
// what the owner keeps instead of a file's content.
func mirror(dir string) (err error) {
	v, err := nfsdev.Open(context.Background(), filepath.Join(dir, "mirror"))
	if err != nil {
		return err
	}
	c := &client{Volume: v}
	entries, err := os.ReadDir(filepath.Join(dir, "export"))
	if err != nil {
		return err
	}
	instead, ierr := os.ReadFile(filepath.Join(dir, "keeps"))
	if _, err := os.Stat(filepath.Join(dir, "earlier")); err == nil { // also a file of an earlier step
		c.touchEarlier()
	}
	for _, e := range entries {
		if os.Mkdir(filepath.Join(dir, "mirrored."+e.Name()), 0o700) != nil {
			continue
		}
		made := c.do(fsapi.Command{Operation: fsapi.Mkdir, Parent: v.Info.Root, Name: e.Name(), Mode: 0o755})
		files, err := os.ReadDir(filepath.Join(dir, "export", e.Name()))
		if err != nil {
			return err
		}
		for _, f := range files {
			if f.IsDir() { // only a step that was cut leaves one, and it is empty
				c.do(fsapi.Command{Operation: fsapi.Mkdir, Parent: made.Attr.Object, Name: f.Name(), Mode: 0o755})
				continue
			}
			data, err := os.ReadFile(filepath.Join(dir, "export", e.Name(), f.Name()))
			info, serr := f.Info()
			if err != nil || serr != nil {
				return fmt.Errorf("%w, %w", err, serr)
			}
			if ierr == nil {
				data = instead
			}
			st := info.Sys().(*syscall.Stat_t)
			if c.err == nil {
				c.put(made.Attr.Object, f.Name(), data, uint16(info.Mode().Perm()), st.Uid, st.Gid)
			}
		}
	}
	if err := v.Close(); err != nil || c.err != nil {
		return fmt.Errorf("mirror: %w, %w", c.err, err)
	}
	configs, err := filepath.Glob(filepath.Join(dir, "db/run/*/config.json"))
	if err != nil || len(configs) != 1 {
		return fmt.Errorf("configurations %q, %w", configs, err)
	}
	raw, err := os.ReadFile(configs[0])
	if err != nil {
		return err
	}
	var config fakeConfig
	if err := json.Unmarshal(raw, &config); err != nil {
		return err
	}
	return config.publish(dir)
}

// publishMirror writes the mirror's journal as that of the fake daemon's volume, and the
// position of its last frame.
func publishMirror(dir string, c fakeConfig) error {
	to, err := fsapi.ParseUUID(c.VolumeID)
	if err != nil {
		return err
	}
	source := filepath.Join(dir, "mirror/source")
	hashes := map[uint64]record.Hash{}
	return filepath.WalkDir(filepath.Join(source, "segments"), func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() || !strings.HasSuffix(path, ".hfj") {
			return err
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		var out []byte
		for len(data) != 0 {
			size := binary.BigEndian.Uint32(data[20:])
			f, err := record.Decode(data[:size])
			if err != nil {
				return err
			}
			data = data[size:]
			from := f.Header.Volume
			f = renamed(reflect.ValueOf(f), from, to).Interface().(record.Record)
			if commit, ok := f.Payload.(record.Commit); ok {
				commit.Mutation.SHA256 = hashes[commit.Mutation.Position.Sequence]
				f.Payload = commit
			}
			frame, err := record.Encode(f)
			if err != nil {
				return fmt.Errorf("frame %d: %w", f.Header.Sequence, err)
			}
			hashes[f.Header.Sequence], out = sha256.Sum256(frame), append(out, frame...)
			h := f.Header
			position, err := json.Marshal(admin.Position{Volume: h.Volume.String(), Generation: h.Generation.String(), Configuration: h.Configuration.String(), Epoch: h.Epoch, Sequence: h.Sequence})
			if err != nil {
				return err
			}
			if err := os.WriteFile(filepath.Join(dir, "position"), position, 0o600); err != nil {
				return err
			}
		}
		name, err := filepath.Rel(source, path)
		if err != nil {
			return err
		}
		at := filepath.Join(c.Volume, "source", name)
		if err := os.MkdirAll(filepath.Dir(at), 0o700); err != nil {
			return err
		}
		return os.WriteFile(at, out, 0o600)
	})
}

// renamed is a copy of a value with another UUID wherever the one was.
func renamed(v reflect.Value, from, to fsapi.UUID) reflect.Value {
	out := reflect.New(v.Type()).Elem()
	out.Set(v)
	switch v.Kind() {
	case reflect.Array:
		if v.Type() == reflect.TypeFor[fsapi.UUID]() && v.Interface() == from {
			out.Set(reflect.ValueOf(to))
		}
	case reflect.Struct:
		for i := range v.NumField() {
			if out.Field(i).CanSet() {
				out.Field(i).Set(renamed(v.Field(i), from, to))
			}
		}
	case reflect.Slice:
		if v.Len() != 0 && v.Type().Elem().Kind() != reflect.Uint8 {
			out.Set(reflect.MakeSlice(v.Type(), v.Len(), v.Len()))
			for i := range v.Len() {
				out.Index(i).Set(renamed(v.Index(i), from, to))
			}
		}
	case reflect.Pointer, reflect.Interface:
		if !v.IsNil() {
			inner := renamed(v.Elem(), from, to)
			if v.Kind() == reflect.Pointer {
				out.Set(inner.Addr())
			} else {
				out.Set(inner)
			}
		}
	}
	return out
}
