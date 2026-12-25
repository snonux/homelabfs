//go:build linux

package fsservice

import (
	"bytes"
	"fmt"
	"testing"

	"git.buetow.org/homelabfs/internal/fsapi"
)

// How soon an ordinary client gets NO_SPACE, for common patterns on a small disk (second look at
// gl5). This file uses nothing newer than el5, so that it also runs in a worktree of an older build:
// the numbers are for comparison. The report has them for 96 MiB.
func TestReviewGl5bHowSoonNoSpace(t *testing.T) {
	const k = 1 << 10
	type client struct {
		*filled
		code fsapi.Errno
	}
	send := func(c *client, cmd fsapi.Command) fsapi.Result {
		r := c.request(cmd)
		if r.Code != fsapi.OK && c.code == fsapi.OK {
			c.code = r.Code
		}
		return r
	}
	// writes gives a new or an old file n bytes from its start, as a program that opens it does.
	open := func(c *client, name string, truncate bool) fsapi.Result {
		return send(c, fsapi.Command{Operation: fsapi.Create, Parent: c.c.Storage.Root, Name: name, Mode: 0o600, Flags: fsapi.OpenFlags{Access: fsapi.ReadWrite, Create: true, Truncate: truncate}})
	}
	write := func(c *client, h fsapi.OpenHandle, at, n int) {
		for off := 0; off < n && c.code == fsapi.OK; off += 64 * k {
			send(c, fsapi.Command{Operation: fsapi.Write, Handle: h, Offset: int64(at + off), Data: bytes.Repeat([]byte{7}, min(n-off, 64*k))})
		}
	}
	cut := func(c *client, o fsapi.Result, size int64) {
		if c.code == fsapi.OK {
			send(c, fsapi.Command{Operation: fsapi.Truncate, Object: o.Attr.Object, Size: size})
		}
	}
	done := func(c *client, o fsapi.Result) {
		if o.Handle != 0 {
			c.request(fsapi.Command{Operation: fsapi.Release, Handle: o.Handle})
			c.request(fsapi.Command{Operation: fsapi.Forget, Object: o.Attr.Object, Count: 1})
		}
	}
	for _, tc := range []struct {
		name string
		do   func(c *client, i int)
	}{
		{"new files of 8 KiB", func(c *client, i int) {
			o := open(c, fmt.Sprint(i), false)
			write(c, o.Handle, 0, 8*k)
			done(c, o)
		}},
		{"40 files of 8 KiB, saved again and again", func(c *client, i int) {
			o := open(c, fmt.Sprint(i%40), true)
			write(c, o.Handle, 0, 8*k)
			done(c, o)
		}},
		{"40 files of 60 KiB, cut to nothing and written with 2 KiB", func(c *client, i int) {
			o := open(c, fmt.Sprint(i%40), true)
			write(c, o.Handle, 0, []int{60 * k, 2 * k}[min(i/40, 1)])
			done(c, o)
		}},
		{"new files of 100 KiB, each cut to 2 KiB", func(c *client, i int) {
			o := open(c, fmt.Sprint(i), false)
			write(c, o.Handle, 0, 100*k)
			cut(c, o, 2*k)
			done(c, o)
		}},
		{"new files of 16 KiB, each cut to 2 KiB and written to 16 KiB again", func(c *client, i int) {
			o := open(c, fmt.Sprint(i), false)
			write(c, o.Handle, 0, 16*k)
			cut(c, o, 2*k)
			write(c, o.Handle, 2*k, 14*k)
			done(c, o)
		}},
		{"saved by a new file and a rename over the old", func(c *client, i int) {
			o := open(c, "tmp", false)
			write(c, o.Handle, 0, 8*k)
			done(c, o)
			if c.code == fsapi.OK {
				root := c.c.Storage.Root
				send(c, fsapi.Command{Operation: fsapi.RenameOp, Parent: root, Name: "tmp", Destination: root, NewName: fmt.Sprint(i % 40)})
			}
		}},
		{"new files of 4 MiB", func(c *client, i int) {
			o := open(c, fmt.Sprint(i), false)
			write(c, o.Handle, 0, 4096*k)
			done(c, o)
		}},
		{"4 KiB at random in a file of 4 MiB", func(c *client, i int) {
			o := open(c, "db", false)
			if i == 0 {
				cut(c, o, 4096*k)
			}
			write(c, o.Handle, i*2654435761%1024*4*k, 4*k)
			done(c, o)
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			f := newFilled(t, smallDisk(t, 48<<20))
			f.c.Limits.LogicalBytes = 128 << 20
			f.start()
			c, n := &client{filled: f}, 0
			for ; c.code == fsapi.OK && n < 2000; n++ {
				tc.do(c, n)
			}
			reserve, _ := f.service.DiskReserve()
			t.Logf("%s: %v at %d; %d KiB free, the reserve %d KiB", tc.name, c.code, n, freeIn(t, f.base)>>10, reserve>>10)
		})
	}
}
