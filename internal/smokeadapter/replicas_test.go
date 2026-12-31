package smokeadapter

import (
	"errors"
	"fmt"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/labrunner"
	"git.buetow.org/homelabfs/internal/labrunner/treedigest"
)

const newestSlot = 26

var nodeIDs = map[string]string{"f0": "11111111-1111-4111-8111-111111111111", "f1": "22222222-2222-4222-8222-222222222222", "f2": "33333333-3333-4333-8333-333333333333"}

// replicated is a lab after L06 whose volume is on three nodes, as far as the plan, the
// record of create and what the nodes answer say. It returns the digest of what the probe
// left, which the controller's records have no part in.
func replicated(t *testing.T) (*machines, string) {
	t.Helper()
	m := written(t)
	live := m.req.Plan.Live
	live.ReplicaInspect = true
	v := &live.Volumes[0]
	v.Replicas = []string{"f1", "f0", "f2"}
	v.ReplicaSSH = []labrunner.SmokeSSH{{Address: "192.0.2.21", Port: 22, User: "operator", HostKeyAlias: "f1"}, v.HostSSH,
		{Address: "192.0.2.22", Port: 22, User: "operator", HostKeyAlias: "f2"}}
	m.pin(t, "keys", "r0 "+hostKey(0)+"\nf0 "+hostKey(1)+"\nf1 "+hostKey(2)+"\nf2 "+hostKey(3)+"\n")
	m.authorize(t)
	record, err := readMade(m.req)
	must(t, err)
	record.Nodes = nodeIDs
	must(t, os.Remove(madePath(m.req)))
	must(t, labrunner.WriteJSON(madePath(m.req), record))
	volume, err := fsapi.ParseUUID(record.VolumeID)
	must(t, err)
	want, err := treedigest.Digest(volume, newestSlot, m.exported(t))
	must(t, err)
	return m, want
}

// answers sets what the nodes answer. "first" is shell that comes before the usual answer and
// can change it: $1 is the node, $2 the volume, $3 the slot, $n how often this node was asked
// for this slot, this time included.
func (m *machines) answers(t *testing.T, digest, first string) {
	t.Helper()
	m.file(t, "replica", fmt.Sprintf(`cd '%s'; echo >>asked.$1.$3; n=$(wc -l <asked.$1.$3)
no() { echo "homelabfs: replica inspection: normalnode: $*" >&2; exit 1; }
case $1 in f0) node=%s;; f1) node=%s;; f2) node=%s;; esac
newest=%d slot=$3 durable=$3 volume=$2 more=
[ $3 = %d ] && digest=%s || digest=%s
%s
[ $3 -le $newest ] || no "A has not published this slot as far as it told this node: slot $3, and A is at $newest"
echo '{"node":"'$node'","volume":"'$volume'","slot":'$slot',"certificate":{"stream_origin":"o","stream_journal":"j","sequence":900,"sha256":"s"},"received":'$slot',"durable":'$durable',"applied":'$slot',"journal_received":901,"journal_durable":900,"digest":"'$digest'","objects":12,"bytes":9'"$more"'}'
`, m.dir, nodeIDs["f0"], nodeIDs["f1"], nodeIDs["f2"], newestSlot, newestSlot, digest, strings.Repeat("e", 64), first))
	for _, name := range []string{"f0", "f1", "f2"} {
		for slot := range 128 {
			if err := os.Remove(m.path(fmt.Sprintf("asked.%s.%d", name, slot))); err != nil && !errors.Is(err, os.ErrNotExist) {
				t.Fatal(err)
			}
		}
	}
}

// ask runs L07 or L08 with so much time beside what one question needs.
func (m *machines) ask(t *testing.T, operation string, spare time.Duration) (labrunner.SmokeReceipt, error) {
	t.Helper()
	m.req.Operation, m.req.Step.ID = operation, operation+"-0"
	m.adapter.pause = 100 * time.Millisecond
	return m.adapter.handle(within(t, askSeconds*time.Second+spare), m.req)
}

// asked are the slots for which the node was asked since the calls before.
func (m *machines) asked(t *testing.T, alias string, before int) (slots []string) {
	t.Helper()
	for _, c := range m.calls(t)[before:] {
		if _, slot, ok := strings.Cut(c, " --slot "); ok && strings.HasPrefix(c, alias) {
			slots = append(slots, strings.TrimSpace(slot))
		}
	}
	return slots
}

func TestReplicaSteps(t *testing.T) {
	t.Parallel()
	m, digest := replicated(t)
	names := m.req.Plan.Live.Volumes[0].Replicas
	const long = 2 * time.Minute // it ends long before
	proven := func(t *testing.T, r labrunner.SmokeReceipt, err error, checkpoint uint64) {
		t.Helper()
		if err != nil || !r.Success || !slices.Equal(r.Checks, labrunner.SmokeChecks(m.req)) || r.Checkpoint != checkpoint || r.OracleDigest != digest || len(r.Replicas) != len(names) || r.IOBytes != 0 || r.Operations != 0 {
			t.Fatalf("%+v, %v", r, err)
		}
		for i, p := range r.Replicas {
			if p != (labrunner.ReplicaPoint{Node: names[i], Received: checkpoint, Durable: checkpoint, Applied: checkpoint, Digest: digest}) {
				t.Errorf("%+v", p)
			}
		}
		if err := labrunner.CheckSmokeMount(m.req.Plan.Live.Volumes[0], r.NFS); err != nil || r.Epoch != 1 || r.Filesystem != "nfs" || r.HostFilesystem != labrunner.SmokeHostFilesystem || r.Owner != "f0" || r.Guest != "r0" {
			t.Errorf("identity: %+v, %v", r, err)
		}
	}
	unproven := func(t *testing.T, r labrunner.SmokeReceipt, err error, want string) {
		t.Helper()
		if err != nil || r.Success || !r.Terminal || !strings.Contains(r.Message, want) {
			t.Fatalf("%q, %v; want %q", r.Message, err, want)
		}
	}
	oracle := func(checkpoint uint64, digest string) { m.req.Checkpoint, m.req.OracleDigest = checkpoint, digest }

	// late is a case that asks until its time is up, with want as the reason. On a busy machine
	// the time may end inside the first look, which then has no reason but that, or an answer
	// that the node gives once (early): again, with twice the time. nap is a pause of the node
	// too long for all that is still to ask.
	late := func(t *testing.T, first func(nap string) string, want string, early ...string) labrunner.SmokeReceipt {
		t.Helper()
		for spare := 5 * time.Second; ; spare *= 2 {
			m.answers(t, digest, first(fmt.Sprintf("%.1f", 0.3*spare.Seconds())))
			r, err := m.ask(t, "L07", spare)
			ended := func(why string) bool { return strings.Contains(r.Message, why) }
			if err == nil && spare < long && slices.ContainsFunc(append(early, "was not asked: too little time is left"), ended) {
				continue
			}
			unproven(t, r, err, want)
			return r
		}
	}
	always := func(first string) func(string) string { return func(string) string { return first } }
	t.Run("caught up", func(t *testing.T) {
		m.answers(t, digest, "")
		before := len(m.sent(t))
		r, err := m.ask(t, "L07", long)
		proven(t, r, err, newestSlot)
		if again := m.sent(t); len(again) != before {
			t.Errorf("scripts were sent: %q", again[before:])
		}
		oracle(newestSlot, digest)
		r, err = m.ask(t, "L08", long)
		proven(t, r, err, newestSlot)
	})
	t.Run("catching up", func(t *testing.T) {
		m.answers(t, digest, `[ $1.$n = f1.1 ] && no "replication not READY: slot $3 is selected in frame 9"
[ $1 = f2 ] && [ $n -le 3 ] && no "A has not published this slot as far as it told this node: slot $3, and A is at 2"`)
		r, err := m.ask(t, "L07", long)
		proven(t, r, err, newestSlot)
	})
	// Behind a takeover the answers name what the authority began with, all the same.
	t.Run("one base", func(t *testing.T) {
		m.answers(t, digest, `more=',"base":"`+strings.Repeat("b", 64)+`"'`)
		r, err := m.ask(t, "L07", long)
		proven(t, r, err, newestSlot)
	})
	t.Run("another base", func(t *testing.T) {
		m.answers(t, digest, `more=',"base":"`+strings.Repeat("b", 64)+`"'; [ $1 = f2 ] && more=',"base":"`+strings.Repeat("c", 64)+`"'`)
		r, err := m.ask(t, "L07", long)
		unproven(t, r, err, "began with another base than on")
	})
	// A daemon that cannot answer now does not say that a slot is the last one.
	t.Run("busy behind the last answer", func(t *testing.T) {
		m.answers(t, strings.Repeat("d", 64), `[ $1.$3.$n = f0.26.1 ] && { echo "homelabfs: busy: another replica inspection runs on this node; ask again" >&2; exit 1; }
[ $3 = 26 ] && digest=`+digest)
		r, err := m.ask(t, "L07", long)
		proven(t, r, err, newestSlot)
	})
	t.Run("another slot behind", func(t *testing.T) { // whatever slot 26 has
		r := late(t, always(`newest=27`), "at its newest slot 27, the records of the steps give")
		if r.Checkpoint != 0 || r.OracleDigest != "" || len(r.Replicas) != 0 {
			t.Errorf("a checkpoint nobody found: %+v", r)
		}
	})
	// The volume moves on after the answer about slot 27: 26 was the newest, and is no more.
	t.Run("a slot published during the search", func(t *testing.T) {
		late(t, always(`[ -e asked.f0.27 ] && [ $3.$n != 27.1 ] && newest=28`), "at its newest slot 28, the records of the steps give")
	})
	t.Run("no time for a second search", func(t *testing.T) {
		late(t, func(nap string) string {
			return `newest=27; [ -e asked.f0.28 ] && [ $(wc -l <asked.f0.28) -gt 1 ] && { newest=100; sleep ` + nap + `; }`
		}, "at its newest slot 27, the records of the steps give")
	})
	t.Run("the words inside another error", func(t *testing.T) {
		late(t, always(`newest=30
[ $1.$3.$n = f0.27.1 ] && no "replication not READY: the authority ended during the rebuild: normalnode: A has not published this slot as far as it told this node: slot 27, and A is at 26"
[ $1.$3.$n = f0.31.1 ] && no "A has not published this slot as far as it told this node: slot 31, and A published none"`), "at its newest slot 30, the records of the steps give",
			"the authority ended during the rebuild", "and A published none")
	})
	// The last round may have no time for every node; what they said before is the reason.
	t.Run("two that are never there", func(t *testing.T) {
		r := late(t, func(nap string) string {
			return `[ $1 = f0 ] || { [ $n -gt 1 ] && sleep ` + nap + `; no "replication not READY"; }`
		}, "async-catchup (f1: ")
		if strings.Count(r.Message, "replication not READY") != 2 || strings.Contains(r.Message, "%!") {
			t.Errorf("%q", r.Message)
		}
	})
	t.Run("nothing published", func(t *testing.T) {
		late(t, always(`newest=0`), "nothing is published yet")
	})
	for name, tc := range map[string]struct{ first, want string }{
		"never there":        {`[ $1 = f2 ] && no "replication not READY"`, "async-catchup (f2: "},
		"another node":       {`[ $1 = f2 ] && node=` + nodeIDs["f1"], "it is of node 2222"},
		"another volume":     {`[ $1 = f2 ] && volume=` + nodeIDs["f1"], "it is of node 3333"},
		"another slot":       {`[ $1 = f2 ] && slot=27`, "and slot 27"},
		"not durable":        {`[ $1 = f2 ] && durable=25`, "do not all reach slot 26"},
		"not a digest":       {`[ $1 = f2 ] && digest=`, `the digest is ""`},
		"a name twice":       {`[ $1 = f2 ] && more=',"slot":26'`, "there twice"},
		"more than one line": {`[ $1 = f2 ] && more='}{'`, "more than one JSON object"},
		"no positions":       {`[ $1 = f2 ] && { echo '{"node":"'$node'","volume":"'$2'","slot":26,"digest":"'$digest'"}'; exit; }`, "does not say certificate"},
	} {
		t.Run(name, func(t *testing.T) {
			before := len(m.calls(t))
			var r labrunner.SmokeReceipt
			if name == "never there" {
				r = late(t, always(tc.first), tc.want)
			} else { // one answer decides: it ends long before
				m.answers(t, digest, tc.first)
				var err error
				r, err = m.ask(t, "L07", long)
				unproven(t, r, err, tc.want)
			}
			if !slices.Equal(r.Checks, []string{"sync-contract"}) || len(r.Replicas) != 2 {
				t.Errorf("%q, %+v", r.Checks, r.Replicas)
			}
			n := len(m.asked(t, "host", before))
			if owner := 10; name == "never there" && n < owner+4 || name != "never there" && n > owner+3 {
				t.Errorf("%d questions", n)
			}
		})
	}
	t.Run("another content", func(t *testing.T) {
		m.answers(t, digest, `[ $1 = f1 ] && digest=`+strings.Repeat("c", 64))
		oracle(newestSlot, digest)
		r, err := m.ask(t, "L08", long)
		unproven(t, r, err, "content-metadata-match (f1: its digest is not")
		if !slices.Equal(r.Checks, []string{"checkpoint-inspection"}) {
			t.Errorf("%q", r.Checks)
		}
	})
	// L08 stays at the checkpoint of L07, whatever came later.
	t.Run("a later slot", func(t *testing.T) {
		m.answers(t, digest, `newest=30`)
		oracle(newestSlot, digest)
		r, err := m.ask(t, "L08", long)
		proven(t, r, err, newestSlot)
	})
	nobodyAsked := func(t *testing.T, operation, want string) {
		t.Helper()
		m.answers(t, digest, "")
		before := len(m.calls(t))
		r, err := m.ask(t, operation, long)
		unproven(t, r, err, want)
		if n := m.asked(t, "host", before); len(n) != 0 {
			t.Errorf("replicas were asked: %q", n)
		}
	}
	t.Run("another oracle", func(t *testing.T) {
		oracle(newestSlot, strings.Repeat("c", 64))
		nobodyAsked(t, "L08", "L07 had")
		oracle(0, digest)
		nobodyAsked(t, "L08", "content-metadata-match (records")
	})
	t.Run("a lost connection", func(t *testing.T) {
		m.answers(t, digest, `[ $1 = f1 ] && exit 255`)
		if r, err := m.ask(t, "L07", long); !isUncertain(err) || r.Terminal {
			t.Fatalf("%+v, %v", r, err)
		}
	})
	t.Run("too little time", func(t *testing.T) {
		m.answers(t, digest, "")
		before := len(m.calls(t))
		r, err := m.ask(t, "L07", -time.Second)
		unproven(t, r, err, "f0 was not asked: too little time is left")
		if strings.Contains(r.Message, "%!") {
			t.Errorf("%q", r.Message)
		}
		if n := m.asked(t, "host", before); len(n) != 0 {
			t.Errorf("asked all the same: %q", n)
		}
	})
	t.Run("off", func(t *testing.T) {
		m.req.Plan.Live.ReplicaInspect = false
		defer func() { m.req.Plan.Live.ReplicaInspect = true }()
		before := len(m.calls(t))
		for _, operation := range []string{"L07", "L08"} {
			r, err := m.ask(t, operation, long)
			unproven(t, r, err, "is off: the plan does not set live.replica_inspect")
		}
		if calls := m.calls(t)[before:]; len(calls) != 0 {
			t.Errorf("sent: %q", calls)
		}
	})
	// What create writes today names no nodes; a record that names others is no better.
	record, err := readMade(m.req)
	must(t, err)
	oracle(newestSlot, digest)
	for name, tc := range map[string]struct {
		nodes map[string]string
		want  string
	}{
		"a volume of one node": {nil, noNodes},
		"a node less":          {map[string]string{"f0": nodeIDs["f0"], "f1": nodeIDs["f1"]}, `gives f2 the node ID ""`},
		"a node twice":         {map[string]string{"f0": nodeIDs["f0"], "f1": nodeIDs["f1"], "f2": nodeIDs["f1"]}, "the same"},
		"another owner":        {map[string]string{"f0": nodeIDs["f2"], "f1": nodeIDs["f1"], "f2": nodeIDs["f0"]}, "the plan"},
		"a node more":          {map[string]string{"f0": nodeIDs["f0"], "f1": nodeIDs["f1"], "f2": nodeIDs["f2"], "f3": "44444444-4444-4444-8444-444444444444"}, "the plan"},
	} {
		t.Run(name, func(t *testing.T) {
			other := record
			other.Nodes = tc.nodes
			must(t, os.Remove(madePath(m.req)))
			must(t, labrunner.WriteJSON(madePath(m.req), other))
			before := len(m.calls(t))
			for _, operation := range []string{"L07", "L08"} {
				nobodyAsked(t, operation, tc.want)
			}
			if calls := m.calls(t)[before:]; len(calls) != 0 {
				t.Errorf("sent: %q", calls)
			}
		})
	}
}

// A node whose installed program is not the candidate is not asked, and neither is anyone
// after a record of a step is gone.
func TestReplicaStepsWithoutTheCandidate(t *testing.T) {
	t.Parallel()
	m, digest := replicated(t)
	m.answers(t, digest, "")
	must(t, writeProgram(m.path("bin", "sha256"), "#!/bin/sh\n[ $H = f2 ] && { echo "+strings.Repeat("b", 64)+"; exit; }\nsha256sum \"$2\" | cut -d' ' -f1\n"))
	before := len(m.calls(t))
	r, err := m.ask(t, "L07", 2*time.Minute)
	if err != nil || r.Success || !strings.Contains(r.Message, "versions (f2: ") || len(m.asked(t, "host", before)) != 0 {
		t.Errorf("%q, %v", r.Message, err)
	}
	req := m.req
	req.Step.ID = "L05-0"
	must(t, os.Remove(operationPath(req)))
	before = len(m.calls(t))
	r, err = m.ask(t, "L07", 2*time.Minute)
	if err != nil || r.Success || !strings.Contains(r.Message, "record of L05") || len(m.calls(t)) != before {
		t.Errorf("%q, %v", r.Message, err)
	}
}
