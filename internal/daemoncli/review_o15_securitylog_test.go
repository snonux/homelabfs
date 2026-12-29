package daemoncli

import (
	"encoding/binary"
	"log/slog"
	"os"
	"path/filepath"
	"sync"
	"testing"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/secevent"
)

// Attacks of the independent review of o15 on the daemon's log and start.

func o15Node(i int) (u fsapi.UUID) {
	u = uuidN(1)
	binary.BigEndian.PutUint16(u[2:], uint16(i))
	return u
}

// Memory stays bounded whatever comes, from many goroutines while it is told, and no event is lost.
func TestReviewO15LogIsBounded(t *testing.T) {
	var out syncBuffer
	l := newSecurityLog(slog.New(slog.NewTextHandler(&out, nil)))
	var wg sync.WaitGroup
	const each = 3000
	for g := range 4 {
		wg.Go(func() {
			for i := range each {
				e := secevent.Event{Reason: secevent.Reason(1 + i%30), Peer: o15Node(i * g), UID: uint32(i)}
				if i%3 == 0 {
					e.Peer, e.Source = fsapi.UUID{}, [16]byte{byte(g), byte(i >> 8), byte(i)}
				}
				l.record(e)
			}
		})
	}
	wg.Go(func() {
		for range 50 {
			l.tell()
		}
	})
	wg.Wait()
	valid, sum := uint64(0), uint64(0)
	for i := range each {
		if secevent.Reason(1 + i%30).Valid() {
			valid += 4
		}
	}
	for _, c := range l.counts {
		sum += c.total
	}
	if len(l.counts) > maxSecurityLines+30 || sum != valid {
		t.Fatalf("%d lines, %d events of %d", len(l.counts), sum, valid)
	}
}

// A control directory of another node, a node.json that is a link, a pipe or too open: the start
// makes nothing in it.
func TestReviewO15NothingInAForeignControlDir(t *testing.T) {
	for name, spoil := range map[string]func(t *testing.T, s *serveCluster, file string){
		"another node": func(t *testing.T, s *serveCluster, file string) {
			raw, err := os.ReadFile(filepath.Join(s.configs[1].ControlDir, "node.json"))
			if err == nil {
				err = os.WriteFile(file, raw, 0o600)
			}
			if err != nil {
				t.Fatal(err)
			}
		},
		"a link": func(t *testing.T, _ *serveCluster, file string) {
			if err := os.Rename(file, file+".x"); err != nil {
				t.Fatal(err)
			}
			if err := os.Symlink(file+".x", file); err != nil {
				t.Fatal(err)
			}
		},
		"open to all": func(t *testing.T, _ *serveCluster, file string) {
			if err := os.Chmod(file, 0o644); err != nil {
				t.Fatal(err)
			}
		},
	} {
		t.Run(name, func(t *testing.T) {
			s := newServeCluster(t)
			c := s.configs[0]
			c.AllOriginAdmin, c.AllOriginSecurityLog = true, true
			writeAllOrigin(t, configName(c), c)
			spoil(t, s, filepath.Join(c.ControlDir, "node.json"))
			before, err := os.ReadDir(c.ControlDir)
			if err != nil {
				t.Fatal(err)
			}
			if err := runReplicationServe(t.Context(), []string{"--config", configName(c)}, new(syncBuffer)); err == nil {
				t.Fatal("started")
			}
			after, err := os.ReadDir(c.ControlDir)
			if err != nil || len(after) != len(before) {
				t.Fatalf("%v, before %v, %v", after, before, err)
			}
		})
	}
}
