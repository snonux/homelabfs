package nfsfront

import (
	"bytes"
	"errors"
	"testing"

	"git.buetow.org/homelabfs/internal/fsapi"
)

var generationA, generationB = fsapi.UUID{0xa}, fsapi.UUID{0xb}

// handleIn is the handle of the object of fh in a generation, or in none.
func handleIn(t *testing.T, fh []byte, generation fsapi.UUID) []byte {
	t.Helper()
	id, _, ok := parseHandle(fh)
	if !ok {
		t.Fatalf("not a handle: %x", fh)
	}
	return (&Server{c: Config{Generation: generation}}).handleOf(id)
}

// restartIn is another server of the same volume, in another generation or in none.
func (r *rig) restartIn(generation fsapi.UUID) (c *client, root []byte) {
	r.t.Helper()
	r.generation = generation
	r.restart()
	c = r.dial()
	return c, c.mnt("/")
}

// argsWith are seedArgs with these handles, which may have any length.
func argsWith(proc uint32, first, second []byte) []byte {
	stub := fhArgs(encodeHandle(stubRoot)).b
	args := bytes.Replace(seedArgs()[proc], stub, fhArgs(first).b, 1)
	return bytes.Replace(args, stub, fhArgs(second).b, 1)
}

// refuses: every procedure answers status to fh, also as the second handle of RENAME and LINK.
func (c *client) refuses(what string, root, fh []byte, status uint32) {
	c.t.Helper()
	for proc := uint32(procGetattr); proc <= procCommit; proc++ {
		if proc == procMknod && status == nfs3ErrBadHandle {
			continue // not supported, whatever the handle
		}
		st, d := c.nfs(proc, argsWith(proc, fh, root))
		if st != status {
			c.t.Errorf("%s, procedure %d: status %d", what, proc, st)
			continue
		}
		bare(c.t, proc, d)
		if proc == procRename || proc == procLink {
			if st, _ := c.nfs(proc, argsWith(proc, root, fh)); st != status {
				c.t.Fatalf("%s as the second handle of procedure %d: status %d", what, proc, st)
			}
		}
	}
}

// Every reply that has a handle has the generation in it, and such a handle is good at every later server of that generation.
func TestEveryHandleHasTheGeneration(t *testing.T) {
	r := newRig(t, nil)
	c, root := r.restartIn(generationA)
	ok := must(t)
	want := append(append(append([]byte("HFS\x02"), r.vol.Info.Volume[:]...), r.vol.Info.Root.Allocation[:]...), generationA[:]...)
	if !bytes.Equal(root, want) {
		t.Fatalf("the root of MOUNT: %x", root)
	}
	file := ok(c.create(root, "file", createGuarded, 0o644))
	dir := ok(c.mkdir(root, "dir", 0o755))
	st, link, _ := c.symlink(root, "link", "file")
	made := map[string][]byte{"file": file, "dir": dir, "link": ok(st, link)}
	listed := c.list(true, root, 4096)
	if len(listed) != len(made) {
		t.Fatal("READDIRPLUS", len(listed))
	}
	for _, e := range listed {
		if found := ok(c.lookup(root, e.name)); !bytes.Equal(e.fh, made[e.name]) || !bytes.Equal(found, e.fh) || !bytes.HasSuffix(e.fh, generationA[:]) {
			t.Fatalf("%s: made %x, listed %x, found %x", e.name, made[e.name], e.fh, found)
		}
	}
	if st, _, _, _ := c.write(file, 0, []byte("data"), stableFileSync); st != nfs3OK {
		t.Fatal("WRITE", st)
	}
	c, again := r.restartIn(generationA)
	if st, got, _ := c.read(file, 0, 16); st != nfs3OK || string(got) != "data" || !bytes.Equal(again, root) {
		t.Fatalf("after a restart: %d %q", st, got)
	}
}

// After a rollback the volume and the objects have the IDs of before. A client that kept its handles gets STALE for every call and changes nothing.
func TestAHandleOfAnotherGenerationIsStale(t *testing.T) {
	r := newRig(t, nil)
	c := r.dial()
	root := c.mnt("/")
	file := must(t)(c.create(root, "name", createGuarded, 0o644))
	c, now := r.restartIn(generationB)
	for what, old := range map[string]fsapi.UUID{"another generation": generationA, "no generation": {}} {
		c.refuses(what, now, handleIn(t, file, old), nfs3ErrStale)
		c.refuses(what+", the root", now, handleIn(t, root, old), nfs3ErrStale)
	}
	file = handleIn(t, file, generationB)
	if st, a := c.getattr(file); st != nfs3OK || a.size != 0 || a.mode != 0o644 {
		t.Fatalf("an old handle changed the file: %d %+v", st, a)
	}
	if names := c.list(false, now, 4096); len(names) != 1 {
		t.Fatalf("an old handle changed the root: %+v", names)
	}
	zero := append(handleIn(t, file, fsapi.UUID{}), make([]byte, generationBytes)...)
	copy(zero, generationHandleMagic[:])
	third := bytes.Clone(file)
	third[3] = 3
	first := bytes.Clone(file)
	first[3] = 1
	for what, fh := range map[string][]byte{"cut": file[:len(file)-1], "without its generation": file[:handleSize], "longer": append(bytes.Clone(file), 0),
		"generation zero": zero, "a third layout": third, "the first layout with more": first, "empty": {}} {
		c.refuses(what, now, fh, nfs3ErrBadHandle)
	}
}

// A single node has no generation. Its handles are as ever, and one with a generation is malformed to it, as before that layout was there.
func TestASingleNodeKnowsNoGeneration(t *testing.T) {
	r := newRig(t, nil)
	c := r.dial()
	root := c.mnt("/")
	if !bytes.Equal(root, encodeHandle(r.vol.Info.Root)) || len(root) != 36 {
		t.Fatalf("%x", root)
	}
	c.refuses("a generation", root, handleIn(t, root, generationA), nfs3ErrBadHandle)
}

// The longer handles count: no page is larger than the client asked for.
func TestPagesHaveRoomForTheGeneration(t *testing.T) {
	r := newRig(t, nil)
	c, root := r.restartIn(generationA)
	for i := range 12 {
		must(t)(c.create(root, string(rune('a'+i)), createGuarded, 0o644))
	}
	for count := uint32(400); count < 1200; count += 4 {
		if p := c.readdir(true, root, 0, [8]byte{}, count); p.status == nfs3OK && p.size > int(count) {
			t.Fatalf("%d bytes and %d entries for a page of %d", p.size, len(p.entries), count)
		}
	}
}

// The M1 export has the first layout only.
func TestObjectModeTakesNoGeneration(t *testing.T) {
	c := objectConfig(t, &objectScript{t: t})
	c.Generation = generationA
	if _, err := New(c); !errors.Is(err, fsapi.Invalid) {
		t.Fatal(err)
	}
}
