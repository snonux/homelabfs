package nativesuite

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

// way is the daemon's line of node n about the way to node peer.
func (s *story) way(n, peer int, lost bool, why string) {
	l := wayLine{Time: at(s.now), Msg: wayBack, Node: tunnelNodes[peer].Replication, Error: why}
	if lost {
		l.Msg = wayLost + "; no connection"
	}
	s.p.Nodes[n].Ways = append(s.p.Nodes[n].Ways, l)
}

func interfaceStory() *story {
	s := newStory("interface-key")
	s.seeds()
	s.stage("missing")
	for label, reason := range map[string]string{"down": "interface wg0 is down", "gone": "interface wg0: no such network interface"} {
		s.event(1, Event{What: "start", Name: Keyless})
		s.event(1, Event{What: "exit", Name: Keyless, Code: 1})
		s.fact(1, "left-"+label, 0, "")
		s.fact(1, "said-"+label, 0, reason)
	}
	s.stage("start")
	s.daemons(0, 1, 2)
	s.good()
	steady := func(name string) {
		s.stage(name)
		for n := range Nodes {
			s.lag(n)
		}
	}
	steady("healthy")
	for i, m := range moves {
		if m.busy {
			s.halt(0, 1, 2)
			s.seedAlso(i)
			s.stage("begin-" + m.name)
			s.daemons(0, 1, 2)
			s.sent(1, 4)
		}
		s.stage(m.name)
		for n, peers := range m.peers {
			if len(peers) > 0 {
				s.fact(n, "changed-"+m.name, 0, fmt.Sprintf("%d.000000000 %d.250000000", at(s.now).Unix(), at(s.now).Unix()))
			}
		}
		s.now++
		for n, peers := range m.peers {
			for _, p := range peers {
				s.way(n, p, true, m.name)
			}
		}
		s.now += 30
		s.ready(false, 0, 1)
		s.stage(m.name + "-back")
		for n, peers := range m.peers {
			for _, p := range peers {
				s.way(n, p, false, m.name)
			}
		}
		s.good()
		for n := range Nodes {
			s.sent(n, 10)
			s.fact(n, "early-"+m.name, 3, ": 300 bytes")
			s.fact(n, "late-"+m.name, 0, "")
			s.fact(n, "reset-"+m.name, 0, "")
			s.fact(n, "seen-"+m.name, 1, "")
		}
	}
	s.halt(0, 1, 2)
	s.stage("start-six")
	s.daemons(0, 1, 2)
	s.good()
	s.fact(0, "listen", 0, "[fd78::1]:32443")
	steady("six")
	s.halt(0, 1, 2)
	for n := range Nodes {
		for o := range Nodes {
			for _, v := range s.p.Nodes[o].Seeds {
				s.p.Nodes[n].Frames = append(s.p.Nodes[n].Frames, OnDisk{Origin: o, Journal: v.Journal, Frames: v.Frames, SHA256: v.SHA256})
			}
		}
	}
	return s
}

// seedAlso gives each node one journal more.
func (s *story) seedAlso(number int) {
	for n := range Nodes {
		v := seedOf(n)
		v.Journal += fmt.Sprintf("-%d", number)
		s.p.Nodes[n].Seeds = append(s.p.Nodes[n].Seeds, v)
	}
}

// sent gives node n a sample in which both others have that many frames of the last of its journals, and all of the others.
func (s *story) sent(n int, frames uint64) {
	v := Sample{T: at(s.now), Converged: frames == 10}
	for i, seed := range s.p.Nodes[n].Seeds {
		c := Copy{Origin: n, Journal: seed.Journal, Through: 10, State: "CURRENT"}
		if i == len(s.p.Nodes[n].Seeds)-1 && frames < 10 {
			c.Through, c.State = frames, "BEHIND"
		}
		for r := range Nodes {
			if c.Replica = r; r != n {
				v.Copies = append(v.Copies, c)
			}
		}
	}
	s.p.Nodes[n].Samples = append(s.p.Nodes[n].Samples, v)
}

func TestInterfaceKeyJudge(t *testing.T) {
	// stray adds a line that has no business in its stage.
	stray := func(n, peer int, lost bool, stage string) func(*story) {
		return func(s *story) {
			r, _ := s.p.Nodes[n].stage(stage)
			s.way(n, peer, lost, stage)
			s.p.Nodes[n].Ways[len(s.p.Nodes[n].Ways)-1].Time = r.from.Add(2 * time.Second)
		}
	}
	without := func(n int, drop func(wayLine) bool) func(*story) {
		return func(s *story) { s.p.Nodes[n].Ways = slices.DeleteFunc(s.p.Nodes[n].Ways, drop) }
	}
	for _, v := range []struct {
		name string
		edit func(*story)
		word string
		why  string
	}{
		{"all is well", func(*story) {}, Held, "node 1, gone: the log says that the way to 10.78.0.3 is lost 1.00 s after the change began"},
		{"what the first 2 s let out is told", func(*story) {}, Held, "node 0, moved: 3 packets with data in clear until 2 s after the change: 300 bytes"},
		{"a late packet with data", func(s *story) {
			s.change(1, "fact", "late-gone", func(e *Event) { e.Code, e.Text = 1, "first: IP" })
		}, Failed, "node 1, late-gone: 1 first: IP"},
		{"a reset with data", func(s *story) { s.change(1, "fact", "reset-busy-gone", func(e *Event) { e.Code = 1 }) }, Failed, "node 1, reset-busy-gone: 1"},
		{"nobody counted the late packets", func(s *story) { s.drop(2, "fact", "late-moved") }, Inconclusive, "node 2 did not measure late-moved"},
		{"tcpdump saw nothing at all", func(s *story) { s.change(0, "fact", "seen-moved", func(e *Event) { e.Code = 0 }) }, Inconclusive, "seen-moved: 0"},
		{"one loss is not in the log", without(1, func(l wayLine) bool { return l.lost() && l.Node == "10.78.0.3" && l.Error == "gone" }), Failed, "node 1, gone: not seen: the log says that the way to 10.78.0.3 is lost"},
		{"one return is not in the log", without(2, func(l wayLine) bool { return !l.lost() }), Failed, "node 2, moved-back: not seen: the log says that the way to 10.78.0.1 is back"},
		{"who has no connection left says nothing", without(1, func(l wayLine) bool { return l.Error == "moved" }), Held, "node 1, moved: no word of the way to 10.78.0.1"},
		{"who lost its way first says nothing", without(1, func(l wayLine) bool { return l.Error == "busy-moved" }), Failed, "node 1, busy-moved: not seen: the log says that the way to 10.78.0.1 is lost"},
		{"an idle connection had just ended", without(1, func(l wayLine) bool { return l.Node == "10.78.0.3" && l.Error == "busy-gone" }), Held, "node 1, busy-gone: no word of the way to 10.78.0.3"},
		{"a return is missing where the loss was not needed", without(1, func(l wayLine) bool { return !l.lost() && l.Error == "moved" }), Failed, "node 1, moved-back: not seen"},
		{"a loss from before the change", func(s *story) {
			for i := range s.p.Nodes[1].Ways {
				s.p.Nodes[1].Ways[i].Time = s.p.Nodes[1].Ways[i].Time.Add(-1500 * time.Millisecond)
			}
		}, Failed, "node 1, gone: not seen"},
		{"what was under way is told", func(*story) {}, Held, "busy-gone: node 0 had 4 of the 10 frames of node 1's journal when the way went"},
		{"nothing was under way", func(s *story) {
			for i, v := range s.p.Nodes[1].Samples {
				for j := range v.Copies {
					s.p.Nodes[1].Samples[i].Copies[j].Through = 10
				}
			}
		}, Inconclusive, "busy-gone: node 0 had 10 of the 10 frames"},
		{"what was under way does not arrive", func(s *story) {
			r, _ := s.p.Nodes[2].stage("busy-moved-back")
			for i, v := range s.p.Nodes[2].Samples {
				s.p.Nodes[2].Samples[i].Converged = v.Converged && !r.holds(v.T)
			}
		}, Failed, "node 2, busy-moved-back: not seen: all it owes is delivered"},
		{"no time of the change", func(s *story) {
			s.change(1, "fact", "changed-gone", func(e *Event) { e.Text = "date: illegal format" })
		}, Inconclusive, "no time of the change"},
		{"a line in a healthy stage", stray(0, 1, true, "healthy"), Failed, "node 0, healthy: the log has, for 10.78.0.2: " + wayLost},
		{"a line over IPv6", stray(2, 0, false, "six"), Failed, "node 2, six: the log has"},
		{"back while the tunnel is gone", stray(1, 0, false, "gone"), Failed, "node 1, gone: the log has"},
		{"lost at a node whose way did not move", stray(0, 1, true, "gone"), Failed, "node 0, gone: the log has"},
		{"READY does not last", func(s *story) {
			r, _ := s.p.Nodes[0].stage("healthy")
			at := slices.IndexFunc(s.p.Nodes[0].Ready, func(l daemonLine) bool { return l.Time.After(r.from) })
			s.p.Nodes[0].Ready = slices.Insert(s.p.Nodes[0].Ready, at, daemonLine{Time: r.from.Add(time.Second)}, daemonLine{Time: r.to.Add(-time.Second), Ready: true})
		}, Failed, "node 0, healthy: not READY for 9 s"},
		{"READY without the interface", func(s *story) {
			s.p.Nodes[1].Ready = slices.DeleteFunc(s.p.Nodes[1].Ready, func(l daemonLine) bool { return !l.Ready })
		}, Failed, "node 1, gone: not seen: READY false"},
		{"it starts without the interface", func(s *story) {
			s.change(1, "exit", Keyless, func(e *Event) { e.Code, e.Asked = 0, true })
		}, Failed, "did not refuse its start"},
		{"it refuses for another reason", func(s *story) {
			s.change(1, "fact", "said-down", func(e *Event) { e.Text = "bind: permission denied" })
		}, Failed, "does not say why: bind"},
		{"the refused start leaves something", func(s *story) {
			s.change(1, "fact", "left-gone", func(e *Event) { e.Code, e.Text = 1, "control/normal-journal" })
		}, Failed, "left-gone: 1 control/normal-journal"},
	} {
		s := interfaceStory()
		v.edit(s)
		got := judgeSecurity(t, s)
		if why := strings.Join(got.Why, "\n"); got.Word != v.word || !strings.Contains(why, v.why) {
			t.Errorf("%s: %s, want %s with %q:\n%s", v.name, got.Word, v.word, v.why, why)
		}
	}
}

// under-way-N holds while node N has a part of this node's last journal.
func TestWaitUnderWay(t *testing.T) {
	s := newStory("interface-key")
	s.seeds()
	s.seedAlso(2)
	for _, v := range []struct {
		frames uint64
		want   bool
	}{{0, false}, {1, true}, {9, true}, {10, false}} {
		s.sent(1, v.frames)
		n := s.p.Nodes[1]
		if ok, err := (Guest{Self: 1}).holds("", "under-way-0", n.Samples[len(n.Samples)-1], n.Seeds); err != nil || ok != v.want {
			t.Errorf("%d frames: %v, %v", v.frames, ok, err)
		}
	}
}

// The lines of the daemon about its interface are read, and are none of the security log's; only a daemon that
// is to have the key gets it.
func TestInterfaceKeyRecord(t *testing.T) {
	dir := t.TempDir()
	log := `{"time":"2026-12-29T21:01:44Z","level":"ERROR","msg":"security: the replication does not leave its interface; no connection with this node until the way is back","node":"10.78.0.1","error":"no way: no such process"}
{"time":"2026-12-29T21:01:45Z","level":"INFO","msg":"security: the way of the replication is back on its interface","node":"10.78.0.1","interface":"wg0"}
{"time":"2026-12-29T21:01:46Z","level":"INFO","msg":"replication READY changed","ready":true}
`
	for name, text := range map[string]string{"events.jsonl": "", "daemon.log": log} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	r := loadNode(dir)
	if len(r.Ways) != 2 || !r.Ways[0].lost() || r.Ways[1].lost() || r.Ways[0].Node != "10.78.0.1" || len(r.Security) != 0 {
		t.Errorf("%+v", r)
	}
	for _, name := range []string{"", "wg0"} {
		if c := (Guest{Interface: name}).daemonConfig("interface-key"); c.AllOriginReplicationInterface != name {
			t.Errorf("%q: the daemon's key is %q", name, c.AllOriginReplicationInterface)
		}
	}
}
