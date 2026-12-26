package daemoncli

import (
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/normalnode"
)

func reviewFirstOptions(t *testing.T) serveOptions {
	t.Helper()
	opts := defaultServeOptions
	opts.restartPort = freePort(t)
	opts.grants, opts.activations = noGrants{}, new(orderedPointer)
	opts.formationDir = freshFormationDir(t)
	opts.replicaBoot = func() string { return "00000000000000000000000000000007" }
	return opts
}

func reviewFirstConfig(c *Config) {
	restartKeys(c)
	c.AllOriginPromises, c.AllOriginPromiseGeneration = true, uuidN(11).String()
}

// No refusal may consume a new launch or write an exchange record.
// Check the journal and the launch history separately.
func TestReviewFirstFormationStartup(t *testing.T) {
	for _, step := range []string{"prior journal", "prior launch", "no coordination"} {
		t.Run(step, func(t *testing.T) {
			s := newServeCluster(t)
			opts := reviewFirstOptions(t)
			c := s.configs[0]
			reviewFirstConfig(&c)
			writeAllOrigin(t, configName(c), c)
			loaded, err := loadConfig(t.Context(), configName(c))
			if err != nil {
				t.Fatal(err)
			}
			switch step {
			case "prior journal":
				reviewFirstMarker(t, c.ControlDir, "normal-journal", "prior")
			case "prior launch":
				reviewFirstMarker(t, c.ControlDir, incarnationsName, uuidN(33).String()+".json")
			case "no coordination":
				opts.activations = nil
			}
			before, err := incarnations(c.ControlDir)
			if err != nil {
				t.Fatal(err)
			}
			srv, err := startReplicationServe(t.Context(), loaded, slog.New(slog.NewTextHandler(io.Discard, nil)), opts)
			if srv != nil {
				closeSolo(t, srv)
			}
			if err == nil || srv != nil {
				t.Fatalf("unexpected start: %v", err)
			}
			after, err := incarnations(c.ControlDir)
			if err != nil || !slices.Equal(before, after) || !emptyDir(opts.formationDir) {
				t.Fatalf("launches %v became %v: %v", before, after, err)
			}
		})
	}
}

func reviewFirstMarker(t *testing.T, root, dir, name string) {
	t.Helper()
	path := filepath.Join(root, dir)
	if err := os.MkdirAll(path, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(path, name), []byte("prior"), 0600); err != nil {
		t.Fatal(err)
	}
}

// An ordered port with the promise floor remains usable without the
// exchange and without an activation reader. It starts no formation.
func TestReviewFirstFormationOff(t *testing.T) {
	s := newServeCluster(t)
	opts := reviewFirstOptions(t)
	opts.formationDir, opts.activations = "", nil
	srv := startSolo(t, s, 0, opts, reviewFirstConfig)
	soloAuthority(t, s, 0)
	if ok, err := srv.node.InstallAuthority(); err != nil || !ok {
		t.Fatalf("ordinary ordered install: %v %v", ok, err)
	}
	if srv.formation != nil || srv.recoveryEndpoint == nil || srv.node.Replication().Ready() == nil {
		t.Fatal("ordered listener without explicit formation changed readiness")
	}
}

// A local output that appeared since startup belongs to someone else.
// Preserve the bytes and stop this pass without claiming completion.
func TestReviewFirstFormationLocalOutput(t *testing.T) {
	s := newServeCluster(t)
	opts := reviewFirstOptions(t)
	srv := startSolo(t, s, 0, opts, reviewFirstConfig)
	soloAuthority(t, s, 0)
	if ok, err := srv.node.InstallAuthority(); err != nil || !ok {
		t.Fatalf("authority: %v %v", ok, err)
	}
	a, ok, err := normalnode.LoadAuthorityFile(s.configs[0].AllOriginAuthority)
	if err != nil || !ok {
		t.Fatalf("authority on disk: %v %v", ok, err)
	}
	opts.activations.(*orderedPointer).value.Store(&passPeer{a: a})
	name := filepath.Join(opts.formationDir, formationFile(srv.node.Identity().Node, "attestation"))
	if err := os.WriteFile(name, []byte("prior"), 0600); err != nil {
		t.Fatal(err)
	}
	srv.formation.step(t.Context(), srv)
	srv.formation.step(t.Context(), srv)
	if !srv.formation.finished || srv.formation.commit.Manifest.Formation.Valid() || srv.node.Replication().Ready() == nil {
		t.Fatal("continued after failing to publish this launch's own attestation")
	}
	if data, err := os.ReadFile(name); err != nil || string(data) != "prior" {
		t.Fatalf("existing output: %q %v", data, err)
	}
}

// Drive one dial-loop step at a time with all connections absent. The
// records can be carried and prepared, but cannot take the place of votes.
func TestReviewFirstFormationCoordination(t *testing.T) {
	s := newServeCluster(t)
	opts := reviewFirstOptions(t)
	for i := range s.configs {
		opts.formationDir = freshFormationDir(t)
		startSolo(t, s, i, opts, reviewFirstConfig)
	}
	a := s.install(0, 1)
	for _, srv := range s.serves {
		if ok, err := srv.node.InstallAuthority(); err != nil || !ok {
			t.Fatalf("authority: %v %v", ok, err)
		}
	}
	pointer := opts.activations.(*orderedPointer)
	reviewAdvanceFormation(t, s, a, false, false, 0)
	pointer.value.Store(&passPeer{a: a})
	reviewAdvanceFormation(t, s, a, true, false, 0)
	carryOrderedRecords(t, s, "attestation")
	other := a
	other.ManifestVersion++
	pointer.value.Store(&passPeer{a: other})
	reviewAdvanceFormation(t, s, a, true, false, 0)
	pointer.value.Store(&passPeer{a: a})
	reviewAdvanceFormation(t, s, a, true, true, 0)
	carryOrderedRecords(t, s, "receipt")
	pointer.value.Store(nil)
	reviewAdvanceFormation(t, s, a, true, true, 0)
	pointer.value.Store(&passPeer{a: a})
	reviewAdvanceFormation(t, s, a, true, true, 3)
}

func reviewAdvanceFormation(t *testing.T, s *serveCluster, a record.NormalAuthority, attested, prepared bool, receipts int) {
	t.Helper()
	for i, srv := range s.serves {
		f := srv.formation
		f.step(t.Context(), srv)
		if f.local.Member.Node.Valid() != attested || f.commit.Manifest.Formation.Valid() != prepared || len(f.commit.Receipts) != receipts || f.finished {
			t.Fatalf("node %d, attested %v, prepared %v, receipts %d, ended %v", i,
				f.local.Member.Node.Valid(), f.commit.Manifest.Formation.Valid(), len(f.commit.Receipts), f.finished)
		}
		if st, ok := srv.node.Readiness().Status(a.Closure); ok && st.Readiness().ServingReady || srv.node.Replication().Ready() == nil {
			t.Fatalf("node %d served before the live votes", i)
		}
	}
}
