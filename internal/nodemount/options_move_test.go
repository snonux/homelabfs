//go:build linux

package nodemount

import (
	"fmt"
	"math/rand/v2"
	"slices"
	"strings"
	"testing"

	"git.buetow.org/homelabfs/internal/guestmount"
)

// checkOptionsBeforeMove is Manager.checkOptions as it was in mount.go before the
// rule moved to options.go (cw3). It is the reference of the test below.
func checkOptionsBeforeMove(m *Manager, r Record, here mountEntry) error {
	for _, o := range append([]string{mode(r)}, guestmount.NoPrivilege...) {
		if !slices.Contains(here.Options, o) {
			return differs("mounted without %s: %v", o, here.Options)
		}
	}
	if !r.bind() && !slices.Contains(here.SBOptions, mode(r)) {
		return differs("superblock without %s: %v", mode(r), here.SBOptions)
	}
	requested := append([]string{fmt.Sprintf("port=%d", r.Port), fmt.Sprintf("mountport=%d", r.Port)}, m.opts...)
	var expected []string
	for _, o := range requested {
		expected = append(expected, guestmount.Shown(o)...)
	}
	for _, o := range expected {
		if !slices.Contains(here.SBOptions, o) {
			return differs("mounted without %s: %v", o, here.SBOptions)
		}
	}
	for _, o := range here.SBOptions {
		name, _, _ := strings.Cut(o, "=")
		if slices.Contains(guestmount.Unwanted, name) && !slices.Contains(expected, o) {
			return differs("mounted with %s: %v", o, here.SBOptions)
		}
	}
	return nil
}

// The lists themselves moved too, so the reference above cannot see a lost entry.
func TestOptionListsAfterMove(t *testing.T) {
	for name, got := range map[string][2]string{
		"fixed":       {strings.Join(guestmount.FixedOptions, ","), "vers=3,proto=tcp,mountproto=tcp,nolock,hard,timeo=600,retrans=2,actimeo=1,lookupcache=positive"},
		"unwanted":    {strings.Join(guestmount.Unwanted, ","), "soft,softerr,softreval,noac,nocto,lookupcache,acregmin,acregmax,acdirmin,acdirmax,noresvport,fsc,nosharecache"},
		"noPrivilege": {strings.Join(guestmount.NoPrivilege, ","), "nosuid,nodev"},
		"ports":       {strings.Join(guestmount.WithPorts(7, []string{"x"}), ","), "port=7,mountport=7,x"},
	} {
		if got[0] != got[1] {
			t.Errorf("%s: %s, want %s", name, got[0], got[1])
		}
	}
}

// The moved rule gives the old verdict and the old text: for stages and binds,
// read-only and writable, for the deployed and for other options of a Manager.
func TestCheckOptionsVerdictUnchangedByMove(t *testing.T) {
	all, err := parseMountinfo(recorded)
	if err != nil {
		t.Fatal(err)
	}
	rng := rand.New(rand.NewPCG(3, 1))
	noise := []string{"ro", "rw", "soft", "softerr", "softreval", "hard", "noac", "nocto", "fsc", "nosharecache", "noresvport",
		"acregmin=1", "acregmin=3", "acregmax=60", "acdirmin", "acdirmax=01", "lookupcache=none", "lookupcache=pos", "lookupcache",
		"port=20490", "port=20491", "mountport=1", "vers=4.2", "proto=udp", "proto=tcp6", "timeo=6", "soft=", "", "=", "nosuid", "nodev"}
	verdicts := map[string]int{}
	for i := range 100000 {
		here := all[0]
		here.Options, here.SBOptions = slices.Clone(here.Options), slices.Clone(here.SBOptions)
		for range rng.IntN(4) {
			list := &here.SBOptions
			if rng.IntN(4) == 0 {
				list = &here.Options
			}
			o, at := noise[rng.IntN(len(noise))], rng.IntN(len(*list)+1)
			switch {
			case rng.IntN(3) == 0 || at == len(*list):
				*list = slices.Insert(*list, at, o)
			case rng.IntN(2) == 0:
				(*list)[at] = o
			default:
				*list = slices.Delete(*list, at, at+1)
			}
		}
		if rng.IntN(50) == 0 {
			here.Options = nil
		}
		m := &Manager{opts: guestmount.FixedOptions}
		if rng.IntN(4) == 0 {
			m.opts = []string{"vers=3", "hard", "soft"} // a test Manager's
		}
		r := Record{Source: "127.0.0.1:/", Port: 20490, ReadOnly: rng.IntN(3) == 0}
		if rng.IntN(2) == 0 {
			r.Staged = "/staged"
		}
		if r.ReadOnly && rng.IntN(2) == 0 {
			here.Options = append(here.Options, "ro")
			if rng.IntN(2) == 0 {
				here.SBOptions = append(here.SBOptions, "ro")
			}
		}
		want, got := checkOptionsBeforeMove(m, r, here), m.checkOptions(r, here)
		if fmt.Sprintf("%#v %v", want == nil, want) != fmt.Sprintf("%#v %v", got == nil, got) {
			t.Fatalf("case %d: before %v, now %v: %+v %+v", i, want, got, r, here)
		}
		verdicts[fmt.Sprintf("bind=%v ro=%v accepted=%v", r.bind(), r.ReadOnly, got == nil)]++
	}
	if len(verdicts) != 8 {
		t.Fatalf("not every kind of verdict was seen: %v", verdicts)
	}
}
