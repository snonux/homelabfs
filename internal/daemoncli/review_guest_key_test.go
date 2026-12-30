package daemoncli

// Independent review of 29d83b6fc: where all_origin_nfs_lab_second_client is refused, and that
// a node without it exports as before.

import (
	"bytes"
	"encoding/json"
	"net/netip"
	"slices"
	"testing"
)

func TestReviewGuestSecondClientKey(t *testing.T) {
	refusedConfigs(t, map[string]func(*Config){
		"without all_origin": func(c *Config) {
			withLabMount(c, "127.0.0.1:20490")
			c.AllOriginNFSLabSecondClient, c.AllOrigin = "127.0.0.2", false
		},
		"without the first": func(c *Config) {
			withLabMount(c, "127.0.0.1:20490")
			c.AllOriginNFSLabClient, c.AllOriginNFSLabSecondClient = "", "127.0.0.2"
		},
		"without the listen address": func(c *Config) {
			withLabMount(c, "127.0.0.1:20490")
			c.AllOriginNFSLabListen, c.AllOriginNFSLabSecondClient = "", "127.0.0.2"
		},
		"with a space": func(c *Config) {
			withLabMount(c, "127.0.0.1:20490")
			c.AllOriginNFSLabSecondClient = " 127.0.0.2"
		},
		"a public one": func(c *Config) {
			withLabMount(c, "10.77.0.1:20490")
			c.AllOriginNFSLabClient, c.AllOriginNFSLabSecondClient = "10.77.0.14", "8.8.8.8"
		},
		"one IPv6 address written twice": func(c *Config) {
			withLabMount(c, "[fd00::1]:20490")
			c.AllOriginNFSLabClient, c.AllOriginNFSLabSecondClient = "fd00::2", "fd00:0::0:2"
		},
		"a zone": func(c *Config) {
			withLabMount(c, "[fd00::1]:20490")
			c.AllOriginNFSLabClient, c.AllOriginNFSLabSecondClient = "fd00::2", "fd00::2%eth0"
		},
	})
	for _, second := range []string{"", "10.77.0.15"} {
		c := newServeCluster(t).configs[0]
		withLabMount(&c, "10.77.0.1:20490")
		c.AllOriginNFSLabClient, c.AllOriginNFSLabSecondClient = "10.77.0.14", second
		got, err := labNFSSettingsOf(c)
		if err != nil {
			t.Fatal(err)
		}
		want := []netip.Addr{netip.MustParseAddr("10.77.0.14")}
		if second != "" {
			want = append(want, netip.MustParseAddr(second))
		}
		if !slices.Equal(got.clients(), want) {
			t.Fatal(got.clients())
		}
		raw, err := json.Marshal(c)
		if err != nil || bytes.Contains(raw, []byte("second_client")) != (second != "") {
			t.Fatalf("%s %v", raw, err)
		}
	}
}

// A guest that has a file open keeps it when it removes the name itself, since its kernel
// renames the file first. The other guest's kernel knows nothing of that: it gets STALE.
func TestReviewGuestRemovesWhatTheOtherHasOpen(t *testing.T) {
	x := startLabMounts(t, func(c *Config) { c.AllOriginNFSLabSecondClient = "127.0.0.2" })
	file := x.create(0, "file")
	if st := x.write(0, file, "saved"); st != 0 {
		t.Fatal(st)
	}
	x.dialFrom("127.0.0.2", 0).remove(t, x.root, "file")
	for _, m := range []int{0, 2} {
		if st, got := x.read(m, file); st != 70 {
			t.Fatalf("READ at %d of a file that the other guest removed: %d %q", m, st, got)
		}
	}
}
