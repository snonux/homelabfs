package daemoncli

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/recovery"
)

func freshFormationDir(t *testing.T) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), uuidN(101).String())
	if err := os.Mkdir(path, 0700); err != nil {
		t.Fatal(err)
	}
	return path
}

func startOrderedFormation(t *testing.T) (*serveCluster, serveOptions, record.NormalAuthority) {
	t.Helper()
	s := newServeCluster(t)
	pointer := new(orderedPointer)
	o := defaultServeOptions
	o.tick, o.timeout = 20*time.Millisecond, 4*time.Second
	o.grants, o.activations = noGrants{}, pointer
	o.restartPort = freePort(t)
	for o.restartPort == s.configs[0].AllOriginPort {
		o.restartPort = freePort(t)
	}
	o.replicaBoot = func() string { return fmt.Sprintf("%032x", 7) }
	t.Cleanup(s.stop)
	for i, c := range s.configs {
		restartKeys(&c)
		c.AllOriginPromises, c.AllOriginPromiseGeneration = true, uuidN(11).String()
		s.configs[i] = c
		writeAllOrigin(t, configName(c), c)
		o.formationDir = freshFormationDir(t)
		s.startOne(i, o)
	}
	a := s.install(0, 1)
	pointer.value.Store(&passPeer{a: a})
	o.formationDir = ""
	return s, o, a
}

// Carry the files without calling any of the formation or readiness APIs.
func carryOrderedRecords(t *testing.T, s *serveCluster, kind string) {
	t.Helper()
	serves := s.serves[:len(s.admitted())]
	for i, src := range serves {
		name := formationFile(src.node.Identity().Node, kind)
		from := filepath.Join(src.opts.formationDir, name)
		var raw []byte
		s.await("complete "+kind, func() bool {
			data, err := os.ReadFile(from)
			if err != nil || len(data) == 0 || data[len(data)-1] != '\n' {
				return false
			}
			raw = data
			return true
		})
		for j, dst := range serves {
			if i == j {
				continue
			}
			path := filepath.Join(dst.opts.formationDir, name)
			if err := os.WriteFile(path+".part", raw, 0600); err != nil {
				t.Fatal(err)
			}
			if err := os.Rename(path+".part", path); err != nil {
				t.Fatal(err)
			}
		}
	}
}

func TestOrderedFormationThenRestart(t *testing.T) {
	s, o, a := startOrderedFormation(t)
	carryOrderedRecords(t, s, "attestation")
	for _, srv := range s.serves {
		if srv.node.Replication().Ready() == nil {
			t.Fatal("attestations alone admitted a member")
		}
	}
	carryOrderedRecords(t, s, "receipt")
	s.await("all members formed", s.allReady)
	prev := s.serves[2].node.Identity()
	s.stopOne(2)
	r := s.serves[0].node.Replication()
	s.await("previous launch drained", func() bool { _, ok := r.SessionWith(prev.Node); return !ok })
	o.restart = true
	o.replicaBoot = func() string { return fmt.Sprintf("%032x", 8) }
	s.startOne(2, o)
	st, known := s.serves[2].node.Readiness().Status(a.Closure)
	if !known || st.Phase != recovery.Serving {
		t.Fatalf("restart %+v: %s", st, s.logs[2].String())
	}
	s.await("rejoined", s.allReady)
	launch, ok := r.Authorizer().Expected(prev.Node)
	if !ok || launch.Incarnation != s.serves[2].node.Identity().Incarnation || launch.Incarnation == prev.Incarnation {
		t.Fatal("wrong incarnation after rejoin")
	}
}

func TestOrderedFormationDirScope(t *testing.T) {
	c, _ := fixtureConfig(t)
	restartKeys(&c)
	c.AllOriginPromises = true
	name := freshFormationDir(t)
	o := serveOptions{formationDir: name, restartPort: 13}
	if err := checkFormationDir(c, o); err != nil {
		t.Fatal(err)
	}
	for _, mutate := range []func(*serveOptions){
		func(o *serveOptions) { o.restart = true },
		func(o *serveOptions) { o.restartPort = 0 },
		func(o *serveOptions) { o.formationDir = c.ControlDir },
		func(o *serveOptions) { o.formationDir = filepath.Dir(name) },
	} {
		bad := o
		mutate(&bad)
		if err := checkFormationDir(c, bad); err == nil {
			t.Fatalf("accepted %v", bad.formationDir)
		}
	}
	if err := os.WriteFile(filepath.Join(name, "prior"), []byte("existing"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := checkFormationDir(c, o); err == nil || errors.Is(err, os.ErrNotExist) {
		t.Fatalf("nonempty: %v", err)
	}
}
