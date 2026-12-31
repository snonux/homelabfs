package nfsfront

import (
	"fmt"
	"slices"
	"testing"
)

// setVar sets a package test hook for the test's lifetime. It is
// registered before the rig, so it is restored after the rig stopped.
func setVar(t *testing.T, v *int, n int) {
	t.Helper()
	old := *v
	*v = n
	t.Cleanup(func() { *v = old })
}

// READDIR eof when the service page is full (task q55, N1; review 555
// mutant M5): a page that holds exactly limit entries is not the end of
// the directory, even when every entry fit the client's count. With the
// real limit (1024) this needs a directory of more than 1024 entries, so
// the test forces a page of 3. A directory of 6 entries ends exactly on a
// page boundary: the third page is empty and only it says eof.
func TestReaddirFullServicePageIsNotEOF(t *testing.T) {
	setVar(t, &maxPageEntries, 3)
	c := newRig(t, nil).dial()
	root := c.mnt("/")
	for _, size := range []int{7, 6} {
		_, dir := c.mkdir(root, fmt.Sprint("d", size), 0o755)
		var want []string
		for i := range size {
			name := fmt.Sprintf("e%d", i)
			if st, _ := c.create(dir, name, createGuarded, 0o644); st != nfs3OK {
				t.Fatal("CREATE", name, st)
			}
			want = append(want, name)
		}
		for _, plus := range []bool{false, true} {
			var got []string
			var pages []int
			var cookie uint64
			var verf [8]byte
			for {
				p := c.readdir(plus, dir, cookie, verf, 65536)
				if p.status != nfs3OK {
					t.Fatal("READDIR", size, plus, p.status)
				}
				pages = append(pages, len(p.entries))
				got = append(got, direntNames(p.entries)...)
				if p.eof || len(p.entries) == 0 || len(pages) > 10 {
					if !p.eof {
						t.Fatalf("size %d plus=%v: empty page without eof", size, plus)
					}
					break
				}
				cookie, verf = p.entries[len(p.entries)-1].cookie, p.verf
			}
			wantPages := map[int][]int{7: {3, 3, 1}, 6: {3, 3, 0}}[size]
			if !slices.Equal(got, want) || !slices.Equal(pages, wantPages) {
				t.Fatalf("size %d plus=%v: listed %v in pages %v, want %v in pages %v", size, plus, got, pages, want, wantPages)
			}
		}
	}
}

// A cookie evicted by another listing answers BAD_COOKIE, never another
// listing's entry (task q55, N2). Eviction is global FIFO over the
// server's table; the test forces a table of 4 cookies. A Linux client
// most likely ends that listing short without an error (known limit,
// docs/NFS2-result.md section 5); a new listing from cookie 0, as a
// fresh opendir sends, must still list the whole directory.
func TestReaddirCookieEvictedByAnotherListing(t *testing.T) {
	setVar(t, &maxCookies, 4)
	r := newRig(t, nil)
	c := r.dial()
	root := c.mnt("/")
	_, a := c.mkdir(root, "a", 0o755)
	_, b := c.mkdir(root, "b", 0o755)
	for _, n := range []string{"a1", "a2", "a3"} {
		c.create(a, n, createGuarded, 0o644)
	}
	for _, n := range []string{"b1", "b2", "b3", "b4"} {
		c.create(b, n, createGuarded, 0o644)
	}
	one := uint32(4 + 4 + fattrSize + 8 + 8 + r.srv.entrySize("a1", false))
	pa := c.readdir(false, a, 0, [8]byte{}, one)
	if pa.status != nfs3OK || len(pa.entries) != 1 || pa.eof {
		t.Fatal("first page of a", pa.status, len(pa.entries), pa.eof)
	}
	held := pa.entries[0].cookie
	// Before eviction the cookie resumes the listing of a.
	if p := c.readdir(false, a, held, pa.verf, one); p.status != nfs3OK || !slices.Equal(direntNames(p.entries), []string{"a2"}) {
		t.Fatal("resume before eviction", p.status, direntNames(p.entries))
	}
	// Another listing issues 4 cookies: the table now holds only b's.
	pb := c.readdir(false, b, 0, [8]byte{}, 65536)
	if pb.status != nfs3OK || len(pb.entries) != 4 || !pb.eof {
		t.Fatal("listing of b", pb.status, len(pb.entries), pb.eof)
	}
	for _, e := range pb.entries {
		if e.cookie == held {
			t.Fatal("cookie number reused by another listing", held)
		}
	}
	if p := c.readdir(false, a, held, pa.verf, 65536); p.status != nfs3ErrBadCookie || len(p.entries) != 0 {
		t.Fatal("evicted cookie: want BAD_COOKIE and no entries, got", p.status, direntNames(p.entries))
	}
	if st := c.readdir(false, b, held, pa.verf, 65536).status; st != nfs3ErrBadCookie {
		t.Fatal("evicted cookie of a used on b", st)
	}
	// b's own cookies still resume b.
	if p := c.readdir(false, b, pb.entries[1].cookie, pb.verf, 65536); p.status != nfs3OK || !slices.Equal(direntNames(p.entries), []string{"b3", "b4"}) {
		t.Fatal("resume of b", p.status, direntNames(p.entries))
	}
	// A new listing from cookie 0 lists the whole directory.
	if names := direntNames(c.list(false, a, 65536)); !slices.Equal(names, []string{"a1", "a2", "a3"}) {
		t.Fatal("restart after BAD_COOKIE", names)
	}
}
