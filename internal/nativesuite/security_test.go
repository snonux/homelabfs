package nativesuite

import (
	"encoding/json"
	"fmt"
	"net/netip"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"git.buetow.org/homelabfs/internal/secevent"
	"git.buetow.org/homelabfs/internal/transport"
)

func (s *story) knock(n int, label, tcp string, session bool) {
	s.event(n, Event{What: "knock", Name: label, TCP: tcp, OK: session})
}

// told is a line of node n's security log, as the daemon writes it.
func (s *story) told(n, count int, reason secevent.Reason, source string) {
	last := secevent.Event{Reason: reason, Source: secevent.SourceOf(netip.MustParseAddr(source)), Direction: uint8(transport.Incoming)}
	s.p.Nodes[n].Security = append(s.p.Nodes[n].Security, securityLine{Time: at(s.now), Reason: reason.String(), New: count, Last: last.String()})
}

func (s *story) fact(n int, name string, number int, text string) {
	s.event(n, Event{What: "fact", Name: name, Code: number, Text: text})
}

func (s *story) listen(addresses ...string) {
	for n, a := range addresses {
		s.fact(n, "listen", 0, a)
	}
}

// clear is what tcpdump counted on nodes 0 and 1.
func (s *story) clear(label string, packets, data int) {
	for _, n := range []int{0, 1} {
		s.fact(n, "clear-"+label, packets, "")
		s.fact(n, "data-"+label, data, "")
	}
}

func outsidersStory() *story {
	s := newStory("outsiders")
	s.daemons(0, 1)
	s.stage("outside")
	s.listen("10.78.0.1:32443", "10.78.0.2:32443")
	s.lag(0)
	s.lag(1)
	for _, p := range []struct {
		n          int
		label, tcp string
	}{{1, "lan", TCPRefused}, {1, "wire", TCPRefused}, {0, "uplink", TCPRefused}, {2, "other-family", TCPRefused}, {1, "lan-into-tunnel", TCPSilent},
		{2, "borrowed-address", TCPSilent}, {2, "forwarded", TCPSilent}, {2, "mesh-peer", TCPOpen}, {2, "natted-as-other", TCPOpen}, {2, "twin", TCPOpen}} {
		s.knock(p.n, p.label, p.tcp, false)
	}
	s.told(0, 4, secevent.TransportSourceRefused, "10.78.0.9")
	s.told(0, 3, secevent.TransportHandshakeRefused, "10.78.0.3")
	s.told(0, 3, secevent.TransportHandshakeRefused, "10.78.0.3")
	s.stage("inside")
	s.knock(2, "control", TCPOpen, true)
	s.knock(2, "natted-as-router", TCPOpen, true)
	s.halt(0, 1)
	return s
}

func lossStory() *story {
	s := newStory("tunnel-loss")
	s.seeds()
	s.stage("control")
	s.knock(1, "clear-control", TCPRefused, false)
	s.fact(1, "clear-control", 2, "")
	s.stage("down")
	s.daemons(0, 1, 2)
	s.lag(0, 1)
	s.lag(2, 1)
	s.listen("10.78.0.1:32443", "10.78.0.2:32443", "10.78.0.3:32443")
	s.stage("up")
	s.good()
	s.stage("lost")
	s.ready(false, 0, 1)
	s.stage("back")
	s.good()
	s.fact(0, "clear-part", 0, "")
	s.fact(1, "clear-part", 0, "")
	s.stage("bare")
	s.clear("bare", 4, 0)
	s.stage("after")
	s.good()
	s.halt(0, 1, 2)
	s.disks()
	return s
}

func routesStory() *story {
	s := newStory("routes-moved")
	s.seeds()
	s.stage("before")
	s.daemons(0, 1, 2)
	s.good()
	s.stage("open")
	s.knock(2, "plain-open", TCPOpen, false)
	s.told(0, 4, secevent.TransportSourceRefused, "172.31.254.2")
	s.knock(2, "spoofed-open", TCPSilent, false)
	s.clear("open", 100, 90)
	s.clear("strong", 9, 0)
	s.stage("guarded")
	s.ready(false, 0, 1)
	s.knock(2, "plain-guarded", TCPSilent, false)
	s.knock(2, "spoofed-guarded", TCPSilent, false)
	for _, n := range []int{0, 1} {
		s.fact(n, "clear-guarded", 0, "")
	}
	s.stage("home")
	s.good()
	s.halt(0, 1, 2)
	s.disks()
	return s
}

func statefulStory() *story {
	s := newStory("stateful")
	for i, l := range []string{"blocks", "lines", "narrow"} {
		bound, floating, clear := 2, 0, 0
		if l == "blocks" {
			bound, floating, clear = 0, 2, 20
		}
		well := func(stage string) {
			s.ready(true, 0, 1, 2)
			for n := range Nodes {
				s.sent(n, 10)
				s.fact(n, "bound-"+stage, bound, "")
				s.fact(n, "floating-"+stage, floating, "")
			}
		}
		s.seedAlso(i)
		s.stage(l)
		s.daemons(0, 1, 2)
		s.ready(true, 0, 1, 2)
		for _, fault := range []string{l + "-moved", l + "-gone"} {
			s.stage(fault)
			if strings.HasSuffix(fault, "-moved") {
				s.sent(1, 4)
				s.now++
				s.fact(1, "changed-"+fault, 0, fmt.Sprintf("%d.0 %d.5", at(s.now).Unix(), at(s.now).Unix()))
			}
			if clear == 0 {
				s.ready(false, 0, 1)
			}
			s.clear(fault, clear, clear/2)
			for _, n := range []int{0, 1} {
				s.fact(n, "cut-"+fault, 20-clear, "")
			}
			s.stage(fault + "-back")
			well(fault + "-back")
		}
		s.halt(0, 1, 2)
	}
	for n := range Nodes {
		for _, v := range s.p.Nodes {
			for _, seed := range v.Seeds {
				s.p.Nodes[n].Frames = append(s.p.Nodes[n].Frames, OnDisk{Origin: seed.Node, Journal: seed.Journal, Frames: seed.Frames, SHA256: seed.SHA256})
			}
		}
	}
	return s
}

func keyStory() *story {
	s := newStory("locked-key")
	s.seeds()
	s.stage("first")
	s.daemons(0, 1, 2)
	s.good()
	s.halt(0, 1, 2)
	s.stage("locked")
	s.fact(0, "locked", 0, "keystatus unavailable, mounted no")
	for _, label := range []string{"after-empty", "after-nodir"} {
		s.event(0, Event{What: "start", Name: Keyless})
		s.event(0, Event{What: "exit", Name: Keyless, Code: 1})
		s.fact(0, label, 0, "keystatus unavailable, mounted no")
	}
	s.stage("unlocked")
	s.daemons(0, 1, 2)
	s.good()
	s.halt(0, 1, 2)
	s.fact(0, "plain-in-send", 1, "")
	s.fact(0, "plain-in-raw", 0, "")
	s.fact(2, "wrong-key", 1, "")
	s.disks()
	s.p.Nodes[2].Restored = slices.Clone(s.p.Nodes[0].Frames)
	return s
}

func replayStory() *story {
	s := newStory("replay")
	s.seeds()
	for _, stage := range []string{"first", "second"} {
		s.stage(stage)
		s.daemons(0, 1, 2)
		s.good()
		s.halt(0, 1, 2)
	}
	s.p.Nodes[0].Ready = append(s.p.Nodes[0].Ready, daemonLine{Time: at(s.now)})
	s.knock(1, "control", TCPOpen, true)
	s.stage("replayed")
	s.knock(1, "old-lifetime", TCPOpen, false)
	s.told(0, 3, secevent.TransportHandshakeRefused, "10.78.0.2")
	s.stage("restarted")
	s.born(1)
	s.end("exit", "daemon", "", true, 1)
	s.stage("again")
	s.daemons(0, 1, 2)
	s.good()
	s.halt(0, 1, 2)
	s.disks()
	return s
}

func sixStory() *story {
	s := newStory("family-six")
	s.seeds()
	s.stage("tunnel")
	s.reach(0, 1, true)
	s.reach(0, 2, true)
	s.reach(1, 2, true)
	s.listen("[fd78::1]:32443")
	s.stage("outside")
	s.knock(2, "other-family", TCPRefused, false)
	s.knock(2, "twin", TCPOpen, false)
	s.knock(2, "mesh-peer", TCPOpen, false)
	s.knock(2, "borrowed-address", TCPSilent, false)
	s.told(0, 4, secevent.TransportSourceRefused, "fd78::9")
	s.told(0, 3, secevent.TransportHandshakeRefused, "fd78::3")
	s.stage("inside")
	s.daemons(0, 1, 2)
	s.good()
	s.halt(0, 1, 2)
	s.stage("control")
	s.daemons(0, 1)
	s.knock(2, "control", TCPOpen, true)
	s.halt(0, 1)
	s.disks()
	return s
}

func judgeSecurity(t *testing.T, s *story) Verdict {
	t.Helper()
	at := slices.IndexFunc(SecurityParts, func(p Part) bool { return p.Name == s.p.Name })
	if at < 0 {
		t.Fatalf("no part %s", s.p.Name)
	}
	return Judge(SecurityParts[at], s.p, PartRecord{})
}

// change edits the one event of node n with that What and Name.
func (s *story) change(n int, what, name string, edit func(*Event)) {
	for i, e := range s.p.Nodes[n].Events {
		if e.What == what && e.Name == name {
			edit(&s.p.Nodes[n].Events[i])
		}
	}
}

func (s *story) drop(n int, what, name string) {
	s.p.Nodes[n].Events = slices.DeleteFunc(s.p.Nodes[n].Events, func(e Event) bool { return e.What == what && e.Name == name })
}

func TestSecurityJudge(t *testing.T) {
	session := func(e *Event) { e.OK = true }
	number := func(n int) func(*Event) { return func(e *Event) { e.Code = n } }
	none := func(*story) {}
	for _, v := range []struct {
		name  string
		story func() *story
		edit  func(*story)
		word  string
		why   string
	}{
		{"outsiders", outsidersStory, none, Held, "FINDING"},
		{"a mesh peer gets in", outsidersStory, func(s *story) { s.change(2, "knock", "mesh-peer", session) }, Failed, "got a session"},
		{"the twin gets in", outsidersStory, func(s *story) { s.change(2, "knock", "twin", session) }, Failed, "got a session"},
		{"a second address", outsidersStory, func(s *story) {
			s.change(0, "fact", "listen", func(e *Event) { e.Text = "*:32443" })
		}, Failed, "want 10.78.0.1:32443 alone"},
		{"the control fails", outsidersStory, func(s *story) { s.change(2, "knock", "control", func(e *Event) { e.OK = false }) }, Inconclusive, "proves nothing"},
		{"the mesh peer does not reach the daemon", outsidersStory, func(s *story) {
			s.change(2, "knock", "mesh-peer", func(e *Event) { e.TCP = TCPSilent })
		}, Inconclusive, "want open"},
		{"a knock is missing", outsidersStory, func(s *story) { s.drop(2, "knock", "forwarded") }, Inconclusive, "did not try"},

		{"nobody wrote down the mesh peer", outsidersStory, func(s *story) { s.p.Nodes[0].Security = s.p.Nodes[0].Security[1:] }, Failed, "has 0 refusals transport-source-refused of 10.78.0.9, want 3"},
		{"one of two from the same address is not in the log", outsidersStory, func(s *story) { s.p.Nodes[0].Security = s.p.Nodes[0].Security[:2] }, Failed, "has 3 refusals transport-handshake-refused of 10.78.0.3, want 6"},
		{"told under another reason", outsidersStory, func(s *story) { s.p.Nodes[0].Security[0].Reason = "transport-source-busy" }, Failed, "has 0 refusals transport-source-refused"},
		{"told of what this node had opened", outsidersStory, func(s *story) {
			l := &s.p.Nodes[0].Security[1]
			l.Last = strings.Replace(l.Last, "direction=1", "direction=2", 1)
		}, Failed, "has 3 refusals transport-handshake-refused"},
		{"told too late", outsidersStory, func(s *story) { s.p.Nodes[0].Security[0].Time = at(s.now) }, Failed, "has 0 refusals transport-source-refused"},

		{"quiet otherwise", lossStory, none, Held, "the security logs are quiet"},
		{"loud in ordinary operation", lossStory, func(s *story) {
			s.told(1, 2, secevent.TransportNegotiationRefused, "10.78.0.1")
		}, Held, "not quiet in ordinary operation): node 1, ending: 2 transport-negotiation-refused, direction 1, source 10.78.0.1"},
		{"loud while the tunnel is gone", lossStory, func(s *story) {
			r, _ := s.p.Nodes[1].stage("lost")
			s.told(1, 2, secevent.TransportHandshakeRefused, "10.78.0.1")
			s.p.Nodes[1].Security[0].Time = r.from
		}, Held, "node 1, lost: its security log has 2 transport-handshake-refused"},
		{"tunnel-loss", lossStory, none, Held, "wg0 gone): node 1 has 4 packets in clear, 0 of them"},
		{"something in clear", lossStory, func(s *story) { s.change(1, "fact", "clear-part", number(3)) }, Failed, "clear-part: 3"},
		{"tcpdump sees nothing", lossStory, func(s *story) { s.change(1, "fact", "clear-control", number(0)) }, Inconclusive, "clear-control: 0"},
		{"READY without a tunnel", lossStory, func(s *story) {
			s.p.Nodes[1].Ready = slices.DeleteFunc(s.p.Nodes[1].Ready, func(l daemonLine) bool { return !l.Ready })
		}, Failed, "READY false"},

		{"routes-moved", routesStory, none, Held, "FINDING (without the filter): node 0 has 100 packets in clear, 90 of them"},
		{"clear behind the filter", routesStory, func(s *story) { s.change(0, "fact", "clear-guarded", number(1)) }, Failed, "clear-guarded: 1"},
		{"a spoofed source gets in", routesStory, func(s *story) { s.change(2, "knock", "spoofed-open", session) }, Failed, "got a session"},

		{"stateful", statefulStory, none, Held, "node 1, clear-lines-gone: 0"},
		{"stateful-six", func() *story {
			s := statefulStory()
			s.p.Name = "stateful-six"
			return s
		}, none, Held, "node 1, clear-narrow-moved: 0"},
		{"the control does not leak", statefulStory, func(s *story) { s.change(0, "fact", "data-blocks-moved", number(0)) }, Inconclusive, "data-blocks-moved: 0"},
		{"the control does not leak once wg0 is gone", statefulStory, func(s *story) { s.change(1, "fact", "clear-blocks-gone", number(0)) }, Inconclusive, "clear-blocks-gone: 0"},
		{"the control has no floating state", statefulStory, func(s *story) { s.change(2, "fact", "floating-blocks-moved-back", number(0)) }, Inconclusive, "floating-blocks-moved-back: 0"},
		{"the lines leak", statefulStory, func(s *story) { s.change(1, "fact", "clear-lines-gone", number(1)) }, Failed, "clear-lines-gone: 1"},
		{"the narrow rules leak", statefulStory, func(s *story) { s.change(0, "fact", "clear-narrow-moved", number(1)) }, Failed, "clear-narrow-moved: 1"},
		{"a new state floats once wg0 is back", statefulStory, func(s *story) { s.change(1, "fact", "floating-lines-gone-back", number(1)) }, Failed, "floating-lines-gone-back: 1"},
		{"no state was seen", statefulStory, func(s *story) { s.change(1, "fact", "bound-lines-moved-back", number(0)) }, Inconclusive, "bound-lines-moved-back: 0"},
		{"nothing was under way in the control", statefulStory, func(s *story) {
			s.p.Nodes[1].Samples = slices.DeleteFunc(s.p.Nodes[1].Samples, func(v Sample) bool { return !v.Converged })
		}, Inconclusive, "blocks-moved: node 0 had 0 of the 0 frames"},
		{"a load does not arrive once the routes are back", statefulStory, func(s *story) {
			r, _ := s.p.Nodes[1].stage("lines-moved-back")
			s.p.Nodes[1].Samples = slices.DeleteFunc(s.p.Nodes[1].Samples, func(v Sample) bool { return r.holds(v.T) })
		}, Failed, "node 1, lines-moved-back: not seen: all it owes is delivered"},
		{"the rules had nothing to stop", statefulStory, func(s *story) { s.change(0, "fact", "cut-lines-moved", number(0)) }, Inconclusive, "cut-lines-moved: 0"},
		{"clear packets were not counted", statefulStory, func(s *story) { s.drop(0, "fact", "clear-lines-moved") }, Inconclusive, "did not measure clear-lines-moved"},
		{"a session lives behind the lines", statefulStory, func(s *story) {
			r, _ := s.p.Nodes[1].stage("lines-moved")
			s.p.Nodes[1].Ready = slices.DeleteFunc(s.p.Nodes[1].Ready, func(l daemonLine) bool { return r.holds(l.Time) })
		}, Failed, "READY false"},

		{"locked-key", keyStory, none, Held, "byte-equal"},
		{"written on the plain parent", keyStory, func(s *story) { s.change(0, "fact", "after-empty", number(2)) }, Failed, "after-empty: 2"},
		{"it starts without its key", keyStory, func(s *story) {
			s.change(0, "exit", Keyless, func(e *Event) { e.Code, e.Asked = 0, true })
		}, Failed, "did not refuse"},
		{"plain bytes in the backup", keyStory, func(s *story) { s.change(0, "fact", "plain-in-raw", number(1)) }, Failed, "plain-in-raw"},
		{"the wrong key opens it", keyStory, func(s *story) { s.change(2, "fact", "wrong-key", number(0)) }, Failed, "wrong-key"},
		{"other bytes come back", keyStory, func(s *story) { s.p.Nodes[2].Restored[1].SHA256 = "other" }, Failed, "restored copy differs"},
		{"nothing comes back", keyStory, func(s *story) { s.p.Nodes[2].Restored = nil }, Inconclusive, "was not read"},
		{"the key was there", keyStory, func(s *story) {
			s.change(0, "fact", "locked", func(e *Event) { e.Text = "keystatus available, mounted no" })
		}, Inconclusive, "was not away"},

		{"replay", replayStory, none, Held, ""},
		{"the old copy serves", replayStory, func(s *story) {
			r, _ := s.p.Nodes[1].stage("restarted")
			s.p.Nodes[1].Ready = append(s.p.Nodes[1].Ready, daemonLine{Time: r.from.Add(5e9), Ready: true})
			slices.SortStableFunc(s.p.Nodes[1].Ready, func(a, b daemonLine) int { return a.Time.Compare(b.Time) })
		}, Failed, "READY after its state was rolled back"},

		{"the old lifetime gets in", replayStory, func(s *story) { s.change(1, "knock", "old-lifetime", session) }, Failed, "got a session"},
		{"nobody wrote down the old lifetime", replayStory, func(s *story) { s.p.Nodes[0].Security = nil }, Failed, "want 3"},
		{"the present one does not", replayStory, func(s *story) {
			s.change(1, "knock", "control", func(e *Event) { e.OK = false })
		}, Inconclusive, "proves nothing"},

		{"family-six", sixStory, none, Held, ""},
		{"no control over IPv6", sixStory, func(s *story) { s.drop(2, "knock", "control") }, Inconclusive, "did not try"},
		{"an IPv6 outsider gets in", sixStory, func(s *story) { s.change(2, "knock", "mesh-peer", session) }, Failed, "got a session"},
	} {
		s := v.story()
		v.edit(s)
		got := judgeSecurity(t, s)
		if why := strings.Join(got.Why, "\n"); got.Word != v.word || !strings.Contains(why, v.why) {
			t.Errorf("%s: %s, want %s with %q:\n%s", v.name, got.Word, v.word, v.why, why)
		}
	}
}

// TestRestoredIsRead: the judge gets the restored disk from the record of the node that read it.
func TestRestoredIsRead(t *testing.T) {
	dir := t.TempDir()
	want := []OnDisk{{Origin: 1, Journal: "j", Frames: 3, SHA256: "s"}}
	raw, _ := json.Marshal(want)
	for name, text := range map[string]string{"events.jsonl": "", "restored.json": string(raw)} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if r := loadNode(dir); r.Damaged != "" || !slices.Equal(r.Restored, want) {
		t.Errorf("%+v", r)
	}
}

// TestSecurityLog: only this suite's daemons have the log, and a node's record has its lines.
func TestSecurityLog(t *testing.T) {
	for _, on := range []bool{false, true} {
		if c := (Guest{Topology: Topology{SecurityLog: on}}).daemonConfig("outsiders"); c.AllOriginSecurityLog != on {
			t.Errorf("SecurityLog %v: the daemon's key is %v", on, c.AllOriginSecurityLog)
		}
	}
	dir := t.TempDir()
	log := `{"time":"2026-12-29T21:01:44Z","level":"WARN","msg":"replication-serve","error":"dial: EOF"}
{"time":"2026-12-29T21:01:45Z","level":"WARN","msg":"security: the daemon refused what came from another","reason":"transport-source-refused","peer":"00000000-0000-0000-0000-000000000000","new":4,"total":4,"last":"reason=transport-source-refused kind=0 direction=1 source=fd78::9"}
panic: no JSON
`
	for name, text := range map[string]string{"events.jsonl": "", "daemon.log": log} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	r := loadNode(dir)
	if r.Damaged != "" || len(r.Security) != 1 || r.Security[0].New != 4 || r.Security[0].field("source") != "fd78::9" || !r.Security[0].incoming() {
		t.Errorf("%+v", r)
	}
}
