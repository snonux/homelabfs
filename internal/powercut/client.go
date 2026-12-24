package powercut

import (
	"context"
	"errors"
	"fmt"
	"os"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/nfsbudget"
	"git.buetow.org/homelabfs/internal/nfsfront/nfsdev"
)

// client drives one open volume through the service interface, as a front end
// does. A reply is the acknowledgement that the test is about.
type client struct{ v *nfsdev.Volume }

func openVolume(ctx context.Context, j Job, o nfsdev.GateOptions) (*client, error) {
	o.Reuse, o.Trim = j.Reuse, j.Trim
	o.Sizes = nfsdev.TrimSizes{SegmentBytes: j.SegmentBytes, IntervalBytes: j.IntervalBytes}
	v, err := nfsdev.OpenGate(ctx, j.Dir, nfsbudget.Default(), o)
	if err != nil {
		return nil, err
	}
	return &client{v}, nil
}

func (c *client) must(cmd fsapi.Command) (fsapi.Result, error) {
	ctx := context.Background()
	cmd.Mount = c.v.Info.Volume
	if cmd.Handle != 0 || cmd.DirectoryRevision != 0 {
		cmd.Generation = c.v.Info.Generation
	}
	if cmd.Operation == fsapi.RenameOp {
		cmd.DestinationMount = cmd.Mount
	}
	fail := func(err error) error { return fmt.Errorf("operation %d on %q: %w", cmd.Operation, cmd.Name, err) }
	r := fsapi.NewRequest(fsapi.Cred{UID: uint32(os.Geteuid()), GID: uint32(os.Getegid())})
	if err := c.v.Service.Dispatch(ctx, r, cmd); err != nil {
		return fsapi.Result{}, fail(err)
	}
	res, err := r.Completion().Wait(ctx)
	if err == nil && res.Code != fsapi.OK {
		err = res.Code
	}
	if err != nil {
		return res, fail(err)
	}
	return res, nil
}

func (c *client) open(name string) (fsapi.OpenHandle, error) {
	l, err := c.must(fsapi.Command{Operation: fsapi.Lookup, Parent: c.v.Info.Root, Name: name})
	if err != nil {
		return 0, err
	}
	o, err := c.must(fsapi.Command{Operation: fsapi.Open, Object: l.Attr.Object, Flags: fsapi.OpenFlags{Access: fsapi.ReadWrite}})
	if err != nil {
		return 0, err
	}
	_, err = c.must(fsapi.Command{Operation: fsapi.Forget, Object: l.Attr.Object, Count: 1})
	return o.Handle, err
}

func (c *client) release(h fsapi.OpenHandle) error {
	_, err := c.must(fsapi.Command{Operation: fsapi.Release, Handle: h})
	return err
}

// run executes one command of the script.
func (c *client) run(o Op) error {
	root := c.v.Info.Root
	switch o.Kind {
	case "create":
		r, err := c.must(fsapi.Command{Operation: fsapi.Create, Parent: root, Name: o.Name, Mode: 0o600, Flags: fsapi.OpenFlags{Access: fsapi.ReadWrite, Create: true, Exclusive: true}})
		if err != nil {
			return err
		}
		_, err = c.must(fsapi.Command{Operation: fsapi.Forget, Object: r.Attr.Object, Count: 1})
		return errors.Join(err, c.release(r.Handle))
	case "rename":
		_, err := c.must(fsapi.Command{Operation: fsapi.RenameOp, Parent: root, Name: o.Name, Destination: root, NewName: o.To})
		return err
	case "unlink":
		_, err := c.must(fsapi.Command{Operation: fsapi.Unlink, Parent: root, Name: o.Name})
		return err
	}
	h, err := c.open(o.Name)
	if err != nil {
		return err
	}
	cmd := fsapi.Command{Operation: fsapi.Write, Handle: h, Offset: o.Off, Data: o.Data}
	switch o.Kind {
	case "truncate":
		cmd = fsapi.Command{Operation: fsapi.Truncate, Handle: h, Size: o.Size}
	case "reap":
		cmd = fsapi.Command{Operation: fsapi.Unlink, Parent: root, Name: o.Name}
	}
	_, err = c.must(cmd)
	return errors.Join(err, c.release(h))
}

// runAligned is run, but it gives a pad the length that brings the next frame to a
// record border of the journal file.
func (c *client) runAligned(dir string, o Op) error {
	if o.Pad {
		size, err := journalSize(dir)
		if err != nil {
			return err
		}
		o.Data = o.Data[:padLength(size)]
	}
	return c.run(o)
}

// names lists the root directory.
func (c *client) names() ([]string, error) {
	var names []string
	cmd := fsapi.Command{Operation: fsapi.Readdir, Object: c.v.Info.Root, Limit: 64, Generation: c.v.Info.Generation}
	for {
		page, err := c.must(cmd)
		if err != nil {
			return nil, err
		}
		for _, e := range page.Entries {
			names = append(names, e.Name)
		}
		if len(page.Entries) < cmd.Limit {
			return names, nil
		}
		cmd.After, cmd.DirectoryRevision = names[len(names)-1], page.DirectoryRevision
	}
}

// snapshot reads every name of the root and every byte of each file.
func (c *client) snapshot() (map[string][]byte, error) {
	names, err := c.names()
	if err != nil {
		return nil, err
	}
	got := map[string][]byte{}
	for _, name := range names {
		h, err := c.open(name)
		if err != nil {
			return nil, err
		}
		const step = 64 << 10
		data := []byte{}
		for {
			r, err := c.must(fsapi.Command{Operation: fsapi.Read, Handle: h, Offset: int64(len(data)), Size: step})
			if err != nil {
				return nil, err
			}
			data = append(data, r.Data...)
			if len(r.Data) < step {
				break
			}
		}
		if err = c.release(h); err != nil {
			return nil, err
		}
		got[name] = data
	}
	return got, nil
}
