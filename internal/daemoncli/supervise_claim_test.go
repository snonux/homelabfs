//go:build linux

package daemoncli

import (
	"encoding/json"
	"errors"
	"log/slog"
	"strings"
	"syscall"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/coord"
	"git.buetow.org/homelabfs/internal/csihostapi"
	"git.buetow.org/homelabfs/internal/csirecord"
)

// claimKey reads and replaces the volume's claim in etcd, past every check.
func (r *csiRig) claimKey() (get func() string, set func(string)) {
	r.t.Helper()
	f := r.file
	client, err := coord.DialEtcd(r.t.Context(), coord.EtcdConfig{Endpoints: f.EtcdEndpoints, CAFile: f.EtcdCA, CertFile: f.EtcdCert, KeyFile: f.EtcdKey, DialTimeout: 5 * time.Second})
	if err != nil {
		r.t.Fatal(err)
	}
	r.t.Cleanup(func() { _ = client.Close() })
	key := "/homelabfs/v1/clusters/" + csiTestCluster.String() + "/claims/" + r.volume.String()
	return func() string {
			r.t.Helper()
			v, err := client.Get(r.t.Context(), key)
			if err != nil || len(v.Kvs) != 1 {
				r.t.Fatal("claim:", v, err)
			}
			return string(v.Kvs[0].Value)
		}, func(text string) {
			r.t.Helper()
			if _, err := client.Put(r.t.Context(), key, text); err != nil {
				r.t.Fatal(err)
			}
		}
}

// loseClaim gives the claim to another worker for one look of the daemon, and back. From
// then on the daemon answers IO, although the claim names its stage.
func (r *csiRig) loseClaim() {
	r.t.Helper()
	get, set := r.claimKey()
	own := get()
	other := strings.Replace(own, `"r0"`, `"r1"`, 1)
	if other == own {
		r.t.Fatal("no worker in the claim:", own)
	}
	set(other)
	for deadline := time.Now().Add(30 * time.Second); r.status().Answer != csihostapi.AnswerRefusing; time.Sleep(10 * time.Millisecond) {
		_ = r.call(csihostapi.OpClaimStatus, csihostapi.ViewRequest{Volume: r.volume, View: r.file.View}, new(json.RawMessage))
		if time.Now().After(deadline) {
			r.t.Fatal("the export goes on")
		}
	}
	set(own)
	r.wantNFS("claim lost", nfs3StatusIO)
}

const sighupWarning = "SIGHUP ALTHOUGH THE STAGE GOT IO"

// TestSuperviseClaimIO (task 7c5): a daemon that answers IO because of its claim is named
// in the log. SIGHUP warns, whether that daemon still runs or was killed meanwhile, and
// then does what it was asked. The new daemon goes on answering IO (task fc5), until an
// operator has ended the stage. A healthy export gets no warning.
func TestSuperviseClaimIO(t *testing.T) {
	r := etcdRig(t)
	s := supervise(t, r, "daemon", probeEnv+"=100ms")
	s.want("serving", "")
	stage := r.stage().Stage
	warned := func(n int) {
		t.Helper()
		log := string(get(t, s.log))
		if got := strings.Count(log, sighupWarning); got != n || strings.Contains(log, "it is not known whether") {
			t.Fatalf("%d warnings, want %d and no doubt", got, n)
		}
	}
	s.signal(syscall.SIGHUP)
	s.want("serving", "")
	warned(0)

	r.loseClaim()
	s.logged("the export answers IO because of its claim", 2) // and again
	s.signal(syscall.SIGHUP)
	pid := s.want("serving", "").PID
	warned(1)
	r.stillRefused("restarted", stage)

	kill(t, pid)
	s.want("refusing", "killed")
	r.wantNFS("killed", nfs3StatusIO)
	s.signal(syscall.SIGHUP)
	s.want("serving", "")
	warned(2)
	r.stillRefused("killed and started", stage)

	kill(t, s.cmd.Process.Pid)
	_ = s.ends()
	daemonGone(t, r)                                 // it kills the daemon that it still reaches, and waits for its lock
	s = supervise(t, r, "daemon", probeEnv+"=100ms") // it knows only what the record says
	s.want("serving", "")
	r.stillRefused("another supervisor", stage)
	s.logged("the export answers IO because of its claim", 2)

	r.servedAnew(stage)
	time.Sleep(500 * time.Millisecond) // the daemon was asked
	s.signal(syscall.SIGHUP)
	s.want("serving", "")
	r.ready()
	warned(0) // in this supervisor's log
}

// servedAnew ends the refused stage as an operator does; the next stage is served.
func (r *csiRig) servedAnew(stage uint64) {
	r.t.Helper()
	if _, err := r.endRefused(stage, true); err != nil {
		r.t.Fatal(err)
	}
	if next := r.stage().Stage; next <= stage {
		r.t.Fatal("generation", next)
	}
	r.wantNFS("a new stage", 0)
}

// stillRefused waits for the daemon's first look: IO, although the claim names the stage.
func (r *csiRig) stillRefused(what string, stage uint64) {
	r.t.Helper()
	for deadline := time.Now().Add(30 * time.Second); r.status().Answer != csihostapi.AnswerRefusing; time.Sleep(10 * time.Millisecond) {
		if time.Now().After(deadline) {
			r.t.Fatalf("%s: %+v", what, r.status())
		}
	}
	r.wantNFS(what, nfs3StatusIO)
	if st := r.status(); st.Ready || st.Stage == nil || st.Stage.Generation != stage {
		r.t.Fatalf("%s: %+v", what, st)
	}
}

// TestSuperviseWarnings (task fc5): which warning SIGHUP gives. Only the mark in the record
// makes it say that the new daemon refuses the stage too; what a daemon said is not enough.
func TestSuperviseWarnings(t *testing.T) {
	plain, mark := []csirecord.Stage{{Generation: 3}}, []csirecord.Stage{{Generation: 3, Refused: true}}
	unknown := errors.New("no answer")
	for _, c := range []struct {
		what    string
		seen    uint64
		stages  []csirecord.Stage
		unknown error
		want    string
	}{
		{"healthy", 0, plain, nil, ""},
		{"not recorded", 3, plain, nil, sighupIO},
		{"records unreadable", 3, nil, nil, sighupIO},
		{"recorded", 3, mark, nil, sighupMarked},
		{"recorded, new supervisor", 0, mark, nil, sighupMarked},
		{"recorded, no answer", 0, mark, unknown, sighupMarked},
		{"no answer", 0, plain, unknown, sighupUnsure},
	} {
		var log strings.Builder
		s := &supervisor{logger: slog.New(slog.NewTextHandler(&log, nil)), claimIO: c.seen}
		s.warnClaim(c.stages, c.unknown)
		for _, text := range []string{sighupIO, sighupMarked, sighupUnsure} {
			if got := strings.Contains(log.String(), text); got != (text == c.want) {
				t.Errorf("%s: %s", c.what, log.String())
			}
		}
	}
}

// TestSuperviseClaimUnknown: a daemon that cannot be asked gives a warning too.
func TestSuperviseClaimUnknown(t *testing.T) {
	r := etcdRig(t)
	s := supervise(t, r, "daemon", probeEnv+"=100ms")
	pid := s.want("serving", "").PID
	r.stage()
	if err := syscall.Kill(pid, syscall.SIGSTOP); err != nil {
		t.Fatal(err)
	}
	s.want("hung", "")
	s.signal(syscall.SIGHUP)
	s.logged("it is not known whether", 1)
	if err := syscall.Kill(pid, syscall.SIGCONT); err != nil {
		t.Fatal(err)
	}
	s.want("serving", "")
}
