package normalnode

import (
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/journal/segment"
	"git.buetow.org/homelabfs/internal/recovery"
)

// Use A's and C's actual journals after two ordinary client calls. The
// successor and the exclusion proof are fixtures. No seal is installed.
func TestFirstSerialHistoryFromClientJournals(t *testing.T) {
	c := newClientWorld(t, 9671, 5*time.Second)
	c.writes(roleC, "first")
	c.writes(roleC, "second")
	c.net.settle()
	a := c.authority
	old := c.nodes[roleC].launch
	cl := c.closureOfA()
	own, err := recovery.ScanStream(t.Context(), c.disks[roleA], cl.serial.Stream(), segment.OriginLimits{})
	if err != nil {
		t.Fatal(err)
	}
	// The view's resolved claims also witness the count for this test,
	// which has no outstanding grant and never retires a claim.
	h := recovery.SerialHistory{Authority: a, Stream: own.Stream, Origin: old, Continuous: true, Frames: own.Frames}
	c.machine(func(cl *closure) {
		h.Frontiers = &recovery.SerialFrontiers{Next: cl.serial.Next(), Issued: uint64(len(cl.view.Claims())), Published: cl.view.Frontiers().Visible}
	})
	if h.Frontiers.Issued != 2 || h.Frontiers.Published == nil || h.Frontiers.Published.Slot.Serial != 2 {
		t.Fatal("need two published slots")
	}
	s := clientSerialSubmission(t, c)
	result := h.Reconcile(s)
	if result.Hold != recovery.Running || result.Seal.IssuedThrough != 2 || len(result.Verdicts) != 2 || len(result.Seal.Retained) != 6 {
		t.Fatalf("first seal: %v %q, %d grants, %d acceptances", result.Hold, result.Reason, len(result.Verdicts), len(result.Seal.Retained))
	}
	for _, v := range result.Verdicts {
		if v.Treatment != recovery.TreatKeep {
			t.Fatalf("published slot became %v", v)
		}
	}
	if _, _, err := recovery.SealFrame(result.Seal, h.Stream, h.Frontiers.Next, a.Sequencer, record.Time{}); err != nil {
		t.Fatal(err)
	}
}

func clientSerialSubmission(t *testing.T, c *clientWorld) recovery.Submission {
	t.Helper()
	return clientSubmissionOf(t, c, scanOfC(t, c))
}

func scanOfC(t *testing.T, c *clientWorld) recovery.Scan {
	t.Helper()
	n := c.nodes[roleC]
	stream := originStream(c.authority, n.launch.Node, n.r.roles.cfg.Journal)
	scan, err := recovery.ScanStream(t.Context(), c.disks[roleC], stream, segment.OriginLimits{})
	if err != nil {
		t.Fatal(err)
	}
	return scan
}

func clientSubmissionOf(t *testing.T, c *clientWorld, scan recovery.Scan) recovery.Submission {
	t.Helper()
	n, a := c.nodes[roleC], c.authority
	next := record.Launch{Node: n.launch.Node, Incarnation: record.UUID{0x61}}
	att := segment.ExclusionAttestation{Cluster: a.Cluster, Old: n.launch, Successor: next, Boot: record.UUID{0x62},
		LocalCache: segment.CacheBootChanged, Clients: segment.ClientsNone, Revocations: []record.Launch{a.Sequencer}}
	raw, err := segment.EncodeExclusionAttestation(att)
	if err != nil {
		t.Fatal(err)
	}
	digest, err := segment.ExclusionAttestationHash(att)
	if err != nil {
		t.Fatal(err)
	}
	hash, err := record.NormalAuthorityHash(a)
	if err != nil {
		t.Fatal(err)
	}
	s := recovery.Submission{Old: n.launch, Successor: next, Attempt: record.UUID{0x63}, Attestation: raw, Exclusion: digest}
	s.Reports, err = recovery.BuildReports(scan, recovery.ReportInput{Authority: hash, Previous: s.Old, Successor: next, Attempt: s.Attempt, Exclusion: digest})
	if err != nil {
		t.Fatal(err)
	}
	return s
}
