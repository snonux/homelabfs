package nfsfront

// Test client calls for the NFS2 procedures (task 555). Each call checks
// that the reply body is consumed exactly, so a wrong reply shape fails.

func diropArgs(dir []byte, name string) *encoder {
	e := fhArgs(dir)
	e.opaque([]byte(name))
	return e
}

// done fails the test unless d is fully and cleanly consumed.
func (c *client) done(d *decoder, what string) {
	c.t.Helper()
	if d.err != nil || len(d.b) != 0 {
		c.t.Fatalf("%s: malformed reply body (%v, %d bytes left)", what, d.err, len(d.b))
	}
}

// sattr is a test sattr3; nil fields are not set.
type sattr struct {
	mode, uid, gid *uint32
	size           *uint64
	atime, mtime   *[2]uint32 // SET_TO_CLIENT_TIME seconds, nanoseconds
	mtimeNow       bool
}

func u32(v uint32) *uint32 { return &v }
func u64(v uint64) *uint64 { return &v }

func (a sattr) encode(e *encoder) {
	for _, p := range []*uint32{a.mode, a.uid, a.gid} {
		e.bool(p != nil)
		if p != nil {
			e.uint32(*p)
		}
	}
	e.bool(a.size != nil)
	if a.size != nil {
		e.uint64(*a.size)
	}
	for i, t := range []*[2]uint32{a.atime, a.mtime} {
		switch {
		case t != nil:
			e.uint32(2)
			e.uint32(t[0])
			e.uint32(t[1])
		case i == 1 && a.mtimeNow:
			e.uint32(1)
		default:
			e.uint32(0)
		}
	}
}

// created decodes a CREATE, MKDIR or SYMLINK reply.
func (c *client) created(proc uint32, args []byte, what string) (uint32, []byte, fattr) {
	c.t.Helper()
	st, d := c.nfs(proc, args)
	var fh []byte
	var a fattr
	if st == nfs3OK {
		if !d.bool() {
			c.t.Fatal(what, "without handle")
		}
		fh = append([]byte(nil), d.opaque(fhLimit)...)
		a, _ = postOp(d)
	}
	skipWcc(d)
	c.done(d, what)
	return st, fh, a
}

func (c *client) mkdir(dir []byte, name string, mode uint32) (uint32, []byte) {
	c.t.Helper()
	e := diropArgs(dir, name)
	sattr{mode: &mode}.encode(e)
	st, fh, _ := c.created(procMkdir, e.b, "MKDIR")
	return st, fh
}

func (c *client) symlink(dir []byte, name, text string) (uint32, []byte, fattr) {
	c.t.Helper()
	e := diropArgs(dir, name)
	sattr{mode: u32(0o777)}.encode(e)
	e.opaque([]byte(text))
	return c.created(procSymlink, e.b, "SYMLINK")
}

func (c *client) createExclusive(dir []byte, name string, verf [8]byte) (uint32, []byte, fattr) {
	c.t.Helper()
	e := diropArgs(dir, name)
	e.uint32(createExclusive)
	e.fixed(verf[:])
	return c.created(procCreate, e.b, "CREATE EXCLUSIVE")
}

func (c *client) readlink(fh []byte) (uint32, string) {
	c.t.Helper()
	st, d := c.nfs(procReadlink, fhArgs(fh).b)
	postOp(d)
	var text string
	if st == nfs3OK {
		text = string(d.opaque(pathDecodeLimit))
	}
	c.done(d, "READLINK")
	return st, text
}

// dirop sends REMOVE or RMDIR.
func (c *client) dirop(proc uint32, dir []byte, name string) uint32 {
	c.t.Helper()
	st, d := c.nfs(proc, diropArgs(dir, name).b)
	skipWcc(d)
	c.done(d, "REMOVE/RMDIR")
	return st
}

func (c *client) rename(from []byte, oldName string, to []byte, newName string) uint32 {
	c.t.Helper()
	e := diropArgs(from, oldName)
	e.opaque(to)
	e.opaque([]byte(newName))
	st, d := c.nfs(procRename, e.b)
	skipWcc(d)
	skipWcc(d)
	c.done(d, "RENAME")
	return st
}

func (c *client) link(fh, dir []byte, name string) (uint32, fattr) {
	c.t.Helper()
	e := fhArgs(fh)
	e.opaque(dir)
	e.opaque([]byte(name))
	st, d := c.nfs(procLink, e.b)
	a, _ := postOp(d)
	skipWcc(d)
	c.done(d, "LINK")
	return st, a
}

func (c *client) getattr(fh []byte) (uint32, fattr) {
	c.t.Helper()
	st, d := c.nfs(procGetattr, fhArgs(fh).b)
	var a fattr
	if st == nfs3OK {
		a = readFattr(d)
	}
	c.done(d, "GETATTR")
	return st, a
}

// setattr sends SETATTR; guard, if not nil, is the expected ctime.
func (c *client) setattr(fh []byte, a sattr, guard *[2]uint32) (uint32, fattr) {
	c.t.Helper()
	e := fhArgs(fh)
	a.encode(e)
	e.bool(guard != nil)
	if guard != nil {
		e.uint32(guard[0])
		e.uint32(guard[1])
	}
	st, d := c.nfs(procSetattr, e.b)
	post, _ := skipWcc(d)
	c.done(d, "SETATTR")
	return st, post
}

// dirent is one decoded READDIR(PLUS) entry.
type dirent struct {
	fileid uint64
	name   string
	cookie uint64
	attr   *fattr
	fh     []byte
}

type dirPage struct {
	status  uint32
	verf    [8]byte
	entries []dirent
	eof     bool
	size    int // bytes of the reply body after the accept status
}

func (c *client) readdir(plus bool, dir []byte, cookie uint64, verf [8]byte, count uint32) dirPage {
	c.t.Helper()
	e := fhArgs(dir)
	e.uint64(cookie)
	e.fixed(verf[:])
	proc := uint32(procReaddir)
	if plus {
		proc = procReaddirplus
		e.uint32(count)
	}
	e.uint32(count)
	st, d := c.nfs(proc, e.b)
	p := dirPage{status: st, size: len(d.b) + 4}
	postOp(d)
	if st != nfs3OK {
		c.done(d, "READDIR error")
		return p
	}
	copy(p.verf[:], d.fixed(8))
	for d.bool() {
		ent := dirent{fileid: d.uint64(), name: string(d.opaque(nameLimit)), cookie: d.uint64()}
		if plus {
			if a, ok := postOp(d); ok {
				ent.attr = &a
			}
			if d.bool() {
				ent.fh = append([]byte(nil), d.opaque(fhLimit)...)
			}
		}
		p.entries = append(p.entries, ent)
		if d.err != nil {
			break
		}
	}
	p.eof = d.bool()
	c.done(d, "READDIR")
	return p
}

// list reads a whole directory in pages of count bytes.
func (c *client) list(plus bool, dir []byte, count uint32) []dirent {
	c.t.Helper()
	var all []dirent
	var cookie uint64
	var verf [8]byte
	for range 100000 {
		p := c.readdir(plus, dir, cookie, verf, count)
		if p.status != nfs3OK {
			c.t.Fatal("READDIR page", p.status)
		}
		all = append(all, p.entries...)
		if p.eof {
			return all
		}
		if len(p.entries) == 0 {
			c.t.Fatal("READDIR: empty page without eof")
		}
		cookie, verf = p.entries[len(p.entries)-1].cookie, p.verf
	}
	c.t.Fatal("READDIR never reached eof")
	return nil
}
