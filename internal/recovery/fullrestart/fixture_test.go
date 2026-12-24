package fullrestart

import (
	"crypto/sha256"
	"fmt"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/recovery/selection"
)

// The R09 fixture world: N0..N2 form R, W is an origin outside R, so
// S = {N0, N1, N2, W}. Every node has an old launch (incarnation 1, ended by
// the cold boot) and a new one (incarnation 2).
const (
	n0 = iota
	n1
	n2
	nw
	nodes
)

var names = [nodes]string{"N0", "N1", "N2", "W"}

func nodeID(n int) record.UUID { return record.UUID{0: 0xA0, 15: byte(n + 1)} }

func oldLaunch(n int) record.Launch {
	return record.Launch{Node: nodeID(n), Incarnation: record.UUID{0: 0x01, 15: byte(n + 1)}}
}

func newLaunch(n int) record.Launch {
	return record.Launch{Node: nodeID(n), Incarnation: record.UUID{0: 0x02, 15: byte(n + 1)}}
}

var (
	cluster  = record.UUID{0: 0xC1}
	oldBoot  = record.UUID{0: 0xB0, 15: 1}
	newBoot  = record.UUID{0: 0xB0, 15: 2}
	observer = record.Launch{Node: record.UUID{0: 0xEE, 15: 1}, Incarnation: record.UUID{0: 0xEE, 15: 2}}
)

func stream(closure byte, n int) record.OriginStream {
	return record.OriginStream{Cluster: cluster, Volume: record.UUID{0: 0x0F, 15: closure}, Generation: record.UUID{0: 0x06, 15: closure},
		Configuration: record.UUID{0: 0x0C, 15: closure}, Epoch: 1, Origin: nodeID(n), Journal: record.UUID{0: 0x0A, 14: closure, 15: byte(n + 1)}}
}

func ref(closure byte, n int, seq uint64, kind uint16) record.NormalRef {
	h := sha256.Sum256(fmt.Appendf(nil, "%d/%d/%d/%d", closure, n, seq, kind))
	return record.NormalRef{Stream: stream(closure, n), Sequence: seq, Creator: oldLaunch(n), Kind: kind, SHA256: record.Hash(h)}
}

// fixture is one closure: its authority and what each node contributes
// from its intact disk after the cold boot.
type fixture struct {
	closure byte
	seq     int // the sequencer node A
	auth    record.NormalAuthority
	contrib [nodes]Contribution
}

// newFixture seeds four slots: serial 1 COMMIT by N2, serial 2 COMMIT by W
// (W's disk holds its only durable fragment), serial 3 DECLINE by the
// owner partner, serial 4 granted to W and never chosen (staged; W's
// sealed report closes it as NO_EFFECT).
func newFixture(closure byte, seq int) *fixture {
	partner := (seq + 1) % 3
	f := &fixture{closure: closure, seq: seq}
	f.auth = record.NormalAuthority{Cluster: cluster, Registry: record.UUID{0: 0x0E}, RegistryRevision: 3, RecoveryGeneration: record.UUID{0: 0x0D, 15: closure},
		Closure: record.UUID{0: 0xCC, 15: closure}, ManifestVersion: 1,
		Admitted:  []record.UUID{nodeID(n0), nodeID(n1), nodeID(n2), nodeID(nw)},
		Volumes:   []record.NormalVolume{{Volume: stream(closure, 0).Volume, Generation: stream(closure, 0).Generation, Configuration: stream(closure, 0).Configuration, Epoch: 1, Replicas: []record.UUID{nodeID(n0), nodeID(n1), nodeID(n2)}}},
		Sequencer: oldLaunch(seq), OwnerPartner: oldLaunch(partner), FenceLineage: []record.Hash{{1}}}
	origins := []int{n2, nw, partner, nw}
	commits := []bool{true, true, false}
	a := &f.contrib[seq]
	a.Ledger, a.Frontier = oldLaunch(seq), &selection.Frontier{Through: 4, Basis: selection.FrontierSealedLedger}
	pos := map[int]uint64{}
	for i, o := range origins {
		serial := uint64(i + 1)
		g := ref(closure, seq, serial, record.NormalGrantKind)
		a.Grants = append(a.Grants, selection.Grant{Ref: g, Serial: serial, Predecessor: serial - 1, Origin: oldLaunch(o)})
		if i < len(commits) {
			pos[o] += 2
			c := &f.contrib[o]
			c.Choices = append(c.Choices, selection.Choice{Ref: ref(closure, o, pos[o], record.NormalChoiceKind), Grant: g, Commit: commits[i],
				Fragments: []record.NormalRef{ref(closure, o, pos[o]-1, record.NormalFragmentKind)}})
		}
	}
	a.Sources = append(a.Sources, record.SourceCoverage{Stream: stream(closure, seq), Holder: oldLaunch(seq), Through: 4, Last: ref(closure, seq, 4, record.NormalGrantKind)})
	for n := range nodes {
		f.close(n, origins, pos[n])
	}
	return f
}

// close adds n's own sealed report and the coverage of its stream.
func (f *fixture) close(n int, origins []int, through uint64) {
	var issued uint64
	for i, o := range origins {
		if o == n {
			issued = uint64(i + 1)
		}
	}
	state := uint8(2)
	if issued > 0 {
		state = 3
	}
	c := &f.contrib[n]
	c.Reports = append(c.Reports, selection.CloseReport{OriginCloseReport: record.OriginCloseReport{Origin: oldLaunch(n), Reporter: oldLaunch(n), State: state, IssuedThrough: issued}})
	c.Disk = &selection.Disk{Node: nodeID(n)}
	if n == f.seq && through == 0 {
		c.Disk.Ends = []selection.End{ownEnd(ref(f.closure, n, 4, record.NormalGrantKind))}
	}
	if through > 0 {
		c.Disk.Ends = []selection.End{ownEnd(ref(f.closure, n, through, record.NormalChoiceKind))}
		c.Sources = append(c.Sources, record.SourceCoverage{Stream: stream(f.closure, n), Holder: oldLaunch(n), Through: through, Last: ref(f.closure, n, through, record.NormalChoiceKind)})
	}
}

// ownEnd is a sealed journal that ends in last.
func ownEnd(last record.NormalRef) selection.End {
	return selection.End{Stream: last.Stream, First: 1, Through: last.Sequence, Frames: map[uint64]record.NormalRef{last.Sequence: last}}
}

func (f *fixture) config() Config {
	var launches []record.Launch
	for n := range nodes {
		launches = append(launches, oldLaunch(n))
	}
	var enrolled []record.UUID
	for n := range nodes {
		enrolled = append(enrolled, nodeID(n))
	}
	return Config{Observer: observer, Predecessors: []Predecessor{{Authority: f.auth, Launches: launches}}, Enrolled: enrolled}
}

// guard is the sim broker's launch guard after the host reboot: every old
// launch recorded under the old host boot ID, the registry continuous.
func guard() Guard {
	g := Guard{Continuous: true, OnlyPath: true, CurrentBoot: newBoot}
	for n := range nodes {
		g.Launches = append(g.Launches, GuardLaunch{Launch: oldLaunch(n), HostBoot: oldBoot})
	}
	return g
}

// permutations returns every order of 0..n-1.
func permutations(n int) [][]int {
	if n == 0 {
		return [][]int{{}}
	}
	var out [][]int
	for _, p := range permutations(n - 1) {
		for i := 0; i <= len(p); i++ {
			q := append(append(append([]int{}, p[:i]...), n-1), p[i:]...)
			out = append(out, q)
		}
	}
	return out
}
