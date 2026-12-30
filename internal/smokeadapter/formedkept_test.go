package smokeadapter

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/admin"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/labrunner"
)

// formedWriting is a lab with a volume on three nodes and a plan that lets the probe write.
func formedWriting(t *testing.T, more string) *machines {
	t.Helper()
	if os.Geteuid() != 0 {
		t.Skip("NOT TESTED: the probe runs as root in the guest")
	}
	m := threeNodes(t)
	m.letWrite(t, "os.umask(0o077)\n"+more)
	m.mustCreate(t)
	return m
}

func (m *machines) position(t *testing.T) *admin.Position {
	t.Helper()
	var p admin.Position
	raw, err := os.ReadFile(m.path("position"))
	must(t, err)
	must(t, json.Unmarshal(raw, &p))
	return &p
}

// nodesHave makes every node answer for all slots up to the owner's newest one, and for that one
// with the digest of what is in the export. first is shell as in answers.
func (m *machines) nodesHave(t *testing.T, first string) {
	t.Helper()
	for name, at := range nodeAt {
		m.file(t, at+"replica", fmt.Sprintf(`no() { echo "homelabfs: replica inspection: normalnode: $*" >&2; exit 1; }
newest=$(sed 's/.*"sequence":\([0-9]*\).*/\1/' '%[1]s/position')
[ $3 = $newest ] && digest=$('%[1]s/bin/homelabfs' tree-digest '%[1]s/export' $2 $3) || digest=%[2]s
%[3]s
[ $3 -le $newest ] || no "A has not published this slot as far as it told this node: slot $3, and A is at $newest"
echo '{"node":"%[4]s","volume":"'$2'","slot":'$3',"certificate":{"stream_origin":"o","stream_journal":"j","sequence":900,"sha256":"s"},"received":'$3',"durable":'$3',"applied":'$3',"journal_received":901,"journal_durable":900,"digest":"'$digest'","objects":12,"bytes":9}'
`, m.dir, strings.Repeat("e", 64), first, nodeIDs[name]))
	}
}

// Each step up to L09 passes on a volume of three nodes, with the real probe's code, and L01 and
// L09 ask every node.
func TestStepsOnThreeNodes(t *testing.T) {
	m := formedWriting(t, "")
	m.hosts(t)
	m.req.Plan.Steps = labrunner.SmokeSteps(m.req.Plan, 60)
	m.nodesHave(t, "")
	for _, operation := range []string{"L01", "L02", "L03", "L04", "L05", "L06", "L09"} {
		r, err := m.step(t, operation)
		want := operation != "L09" // its used bytes need live.daemon_facts
		if err != nil || r.Success != want || !want && (!slices.Contains(r.Checks, "bounded-lag") || r.Message != "not proven: bounded-resources ("+noUsedBytes+")") {
			t.Fatalf("%s: %q, %q, %v", operation, r.Checks, r.Message, err)
		}
		check, slot := map[string]string{"L01": "replicas-ready", "L09": "bounded-lag"}[operation], m.position(t).Sequence
		if check == "" {
			continue
		}
		var seen map[string]admin.ReplicaInspection
		must(t, json.Unmarshal(r.Evidence[check], &seen))
		for name := range nodeAt {
			if seen[name].Slot != slot {
				t.Errorf("%s: %s at %+v, want slot %d", operation, name, seen[name], slot)
			}
		}
	}
}

// A node that does not have the new volume, or not in time, keeps L01 and L09 from passing.
func TestNodesThatAreNotReady(t *testing.T) {
	const silent = `[ $1 = f2 ] && no "replication not READY: slot $3 is selected in frame 9"`
	m := formedWriting(t, "")
	m.req.Plan.Steps = labrunner.SmokeSteps(m.req.Plan, 60)
	m.adapter.pause = 0
	var took time.Duration // of an L01 that waits for nobody: a slow machine needs more beside the questions
	for name, tc := range map[string]struct{ first, want string }{
		"another tree at B": {`[ $1 = f2 ] && digest=` + strings.Repeat("d", 64), "f2: at slot 1 it has not the expected tree"},
		"another volume":    {`[ $1 = f1 ] && set -- $1 ` + nodeIDs["f0"] + ` $3`, "f1: not an answer to the question"},
	} {
		m.nodesHave(t, tc.first)
		start := time.Now()
		if r, err := m.step(t, "L01"); err != nil || r.Success || slices.Contains(r.Checks, "replicas-ready") || !strings.Contains(r.Message, "not proven: replicas-ready (") || !strings.Contains(r.Message, tc.want) {
			t.Errorf("%s: %q, %v", name, r.Message, err)
		}
		took = max(took, time.Since(start))
	}
	for _, operation := range treeSteps { // L09 wants their records
		if r, err := m.step(t, operation); err != nil || !r.Success {
			t.Fatalf("%s: %q, %v", operation, r.Message, err)
		}
	}
	m.nodesHave(t, silent)
	m.req.Operation, m.req.Step.ID = "L01", "L01-0"
	if r, err := m.adapter.handle(within(t, askSeconds*time.Second+max(8*time.Second, 3*took)), m.req); err != nil || r.Success || !strings.Contains(r.Message, "replicas-ready (f2: ") {
		t.Errorf("L01, B silent: %q, %v", r.Message, err)
	}
	m.req.Operation, m.req.Step.ID = "L09", "L09-0"
	if r, err := m.adapter.handle(within(t, askSeconds*time.Second+max(12*time.Second, 4*took)), m.req); err != nil || slices.Contains(r.Checks, "bounded-lag") || !strings.Contains(r.Message, "bounded-lag (f2: ") || !slices.Contains(r.Checks, "bounded-mix") {
		t.Errorf("L09, B silent: %q, %q, %v", r.Checks, r.Message, err)
	}
}

// What the journal of the owner's disk says decides: a content that it has otherwise, and
// frames that contradict each other or the daemon's position, are no proof.
func TestReplayFormedRefusals(t *testing.T) {
	m := formedWriting(t, "")
	record0, err := readMade(m.req)
	must(t, err)
	v := m.req.Plan.Live.Volumes[0]
	from := m.position(t)
	if r, err := m.step(t, "L03"); err != nil || !r.Success {
		t.Fatalf("%q, %v", r.Message, err)
	}
	to, o := m.position(t), m.recorded(t)
	want, err := formedRange(m.req.PlanHash, v, record0, from, to)
	must(t, err)
	files, err := filepath.Glob(m.path(m.formedAt(), "normal-journal/origin-v3/*/*/*/*/*/*/*/s*.hfsn"))
	must(t, err)
	slices.Sort(files)
	var frames [][]byte
	for _, f := range files {
		raw, err := os.ReadFile(f)
		must(t, err)
		frames = append(frames, raw)
	}
	said := func(frames [][]byte) []byte {
		all := bytes.Join(frames, nil)
		return append(append(fmt.Appendf(nil, "%d\n", len(all)), all...), '\n')
	}
	kept, err := replayFormed(said(frames), want, o)
	if err == nil {
		err = o.matches(kept)
	}
	must(t, err)

	// with is the journal with another payload in one of the frames of the step's second slot:
	// 0 its grant, 1 the choice, 2 the result.
	slot := int(from.Sequence) + 1
	with := func(which int, change func(any) any) [][]byte {
		out := slices.Clone(frames)
		at := 3*slot + which
		r, err := record.DecodeNormal(out[at])
		must(t, err)
		if other, ok := change(r.Payload).(record.NormalRecord); ok { // another frame at this place
			other.Sequence = r.Sequence
			r = other
		} else {
			r.Payload = change(r.Payload)
		}
		out[at], err = record.EncodeNormal(r)
		must(t, err)
		return out
	}
	payload := func(slot, which int) any {
		r, err := record.DecodeNormal(frames[3*(slot-1)+which])
		must(t, err)
		return r
	}
	declined := with(1, func(p any) any { c := p.(record.OriginChoice); c.Choice, c.Prepared = 2, nil; return c })
	for name, tc := range map[string]struct {
		out  []byte
		want string
	}{
		"cut off":                     {said(frames)[:1000], "did not arrive whole"},
		"no count":                    {[]byte("x\n\n"), "did not arrive whole"},
		"no choice":                   {said(with(1, func(any) any { return payload(1, 0) })), "a second grant for slot 1"},
		"a choice for another slot":   {said(with(1, func(any) any { return payload(1, 1) })), "a second choice for slot 1"},
		"a result for another slot":   {said(with(2, func(any) any { return payload(1, 2) })), "the second one"},
		"declined and yet a result":   {said(declined), "not what was granted"},
		"another result than granted": {said(with(2, func(p any) any { r := p.(record.NormalResult); r.Value.Code = 5; return r })), "not what was granted"},
		"another certificate":         {said(with(2, func(p any) any { r := p.(record.NormalResult); r.Selected.Certificate.SHA256[0]++; return r })), "does not follow the one before it"},
	} {
		if kept, err := replayFormed(tc.out, want, o); err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s: %v, %v; want %q", name, kept, err, tc.want)
		}
	}
	// A slot that is another step's, or one that is missing in the daemon's count.
	wider := want
	wider.To++
	if _, err := replayFormed(said(frames), wider, o); err == nil || !strings.Contains(err.Error(), errInFlight.Error()) {
		t.Errorf("a slot that C did not write: %v", err)
	}
	fewer := want
	fewer.From++
	if kept, err := replayFormed(said(frames), fewer, o); err == nil {
		t.Errorf("without the step's first slot: %v", kept)
	}
	for name, change := range map[string]func(*admin.Position){"no progress": func(p *admin.Position) { p.Sequence = from.Sequence }, "another epoch": func(p *admin.Position) { p.Epoch++ },
		"another configuration": func(p *admin.Position) { p.Configuration = p.Volume }} {
		p := *to
		change(&p)
		if r, err := formedRange(m.req.PlanHash, v, record0, from, &p); err == nil {
			t.Errorf("%s: %+v", name, r)
		}
	}
}
