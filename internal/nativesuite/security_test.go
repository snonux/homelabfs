package nativesuite

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func (s *story) knock(n int, label, tcp string, session bool) {
	s.event(n, Event{What: "knock", Name: label, TCP: tcp, OK: session})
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

		{"tunnel-loss", lossStory, none, Held, "wg0 gone): node 1 has 4 packets in clear, 0 of them"},
		{"something in clear", lossStory, func(s *story) { s.change(1, "fact", "clear-part", number(3)) }, Failed, "clear-part: 3"},
		{"tcpdump sees nothing", lossStory, func(s *story) { s.change(1, "fact", "clear-control", number(0)) }, Inconclusive, "clear-control: 0"},
		{"READY without a tunnel", lossStory, func(s *story) {
			s.p.Nodes[1].Ready = slices.DeleteFunc(s.p.Nodes[1].Ready, func(l daemonLine) bool { return !l.Ready })
		}, Failed, "READY false"},

		{"routes-moved", routesStory, none, Held, "FINDING (without the filter): node 0 has 100 packets in clear, 90 of them"},
		{"clear behind the filter", routesStory, func(s *story) { s.change(0, "fact", "clear-guarded", number(1)) }, Failed, "clear-guarded: 1"},
		{"a spoofed source gets in", routesStory, func(s *story) { s.change(2, "knock", "spoofed-open", session) }, Failed, "got a session"},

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
			r, _ := s.p.Nodes[1].stage("replayed")
			s.p.Nodes[1].Ready = append(s.p.Nodes[1].Ready, daemonLine{Time: r.from.Add(5e9), Ready: true})
			slices.SortStableFunc(s.p.Nodes[1].Ready, func(a, b daemonLine) int { return a.Time.Compare(b.Time) })
		}, Failed, "READY after its state was rolled back"},

		{"the old lifetime gets in", replayStory, func(s *story) { s.change(1, "knock", "old-lifetime", session) }, Failed, "got a session"},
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
