//go:build linux

package daemoncli

import (
	"encoding/json"
	"strings"
	"syscall"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/coord"
	"git.buetow.org/homelabfs/internal/csihostapi"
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
// then does what it was asked. A healthy export gets no warning.
func TestSuperviseClaimIO(t *testing.T) {
	r := etcdRig(t)
	s := supervise(t, r, "daemon", probeEnv+"=100ms")
	s.want("serving", "")
	staged := r.stage()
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
	r.ready() // the new daemon has forgotten it: this is what the warning is about
	r.wantNFS("restarted", 0)

	r.loseClaim()
	s.logged(`"msg":"the export answers IO because of its claim`, 4)
	kill(t, pid)
	s.want("refusing", "killed")
	r.adopted()
	s.signal(syscall.SIGHUP)
	pid = s.want("serving", "").PID
	warned(2)

	r.ready()
	time.Sleep(500 * time.Millisecond) // the new daemon was asked
	kill(t, pid)
	s.want("refusing", "killed")
	r.adopted()
	s.signal(syscall.SIGHUP)
	s.want("serving", "")
	warned(2)

	r.loseClaim()
	s.logged("the export answers IO because of its claim", 5)
	if st := r.status(); st.Stage == nil || st.Stage.Generation != staged.Stage {
		t.Fatalf("status %+v", st)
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
