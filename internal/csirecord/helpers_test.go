package csirecord

import (
	"context"
	"errors"
	"strings"
	"testing"

	"git.buetow.org/homelabfs/internal/vfs"
)

var (
	testCluster = tid(1)
	volA, volB  = tid(10), tid(11)
	boot1       = tid(20)
	boot2       = tid(21)
)

func tid(b byte) ID { var id ID; id[0], id[15] = 1, b; return id }

func auth(incarnation byte, epoch uint64) Authority {
	return Authority{Incarnation: tid(incarnation), Epoch: epoch, Closure: strings.Repeat("ab", 32)}
}

func simFS(t *testing.T, config vfs.Config) *vfs.Simulator {
	t.Helper()
	fs, err := vfs.NewSimulator(config)
	if err != nil {
		t.Fatal(err)
	}
	return fs
}

// newHost creates and opens the records of one worker; its store ID and first
// incarnation derive from n.
func newHost(t *testing.T, claims ClaimStore, worker string, n byte) (*Store, *vfs.Simulator) {
	t.Helper()
	fs := simFS(t, vfs.Config{})
	if err := Create(t.Context(), fs, testCluster, tid(n), worker); err != nil {
		t.Fatal(err)
	}
	return reopen(t, fs, claims, n+100), fs
}

func reopen(t *testing.T, fs vfs.FS, claims ClaimStore, incarnation byte) *Store {
	t.Helper()
	s, err := Open(t.Context(), fs, claims, tid(incarnation))
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func memoryClaims(t *testing.T, volumes ...ID) *MemoryClaims {
	t.Helper()
	m := NewMemoryClaims(testCluster)
	for _, v := range volumes {
		if err := ProvisionClaim(t.Context(), m, v); err != nil {
			t.Fatal(err)
		}
	}
	return m
}

func stageReq(volume, boot ID, a Authority) StageRequest {
	return StageRequest{Volume: volume, View: "music-writer", Boot: boot, Mode: SingleNodeWriter, Authority: a}
}

func ref(volume ID, stage uint64) StageRef {
	return StageRef{Volume: volume, View: "music-writer", Boot: boot1, Stage: stage}
}

// refBoot is ref for a caller in another guest boot than boot1.
func refBoot(volume, boot ID, stage uint64) StageRef {
	r := ref(volume, stage)
	r.Boot = boot
	return r
}

func pubReq(volume ID, stage uint64, pod string, a Authority) PublishRequest {
	return PublishRequest{StageRef: ref(volume, stage), Pod: pod, Target: "/pods/" + pod + "/mount", Mode: SingleNodeWriter, Authority: a}
}

// stage is Stage for a caller that sends the installed authority.
func (s *Store) stage(ctx context.Context, r StageRequest) (uint64, error) {
	return s.Stage(ctx, r, r.Authority)
}

func revoked(context.Context) error { return nil }

func mustStage(t *testing.T, s *Store, r StageRequest) uint64 {
	t.Helper()
	g, err := s.stage(t.Context(), r)
	if err != nil {
		t.Fatalf("stage: %v", err)
	}
	return g
}

func mustPublish(t *testing.T, s *Store, r PublishRequest) uint64 {
	t.Helper()
	g, err := s.Publish(t.Context(), r)
	if err != nil {
		t.Fatalf("publish: %v", err)
	}
	return g
}

func mustClaim(t *testing.T, claims ClaimStore, volume ID) Claim {
	t.Helper()
	r, err := ReadClaim(t.Context(), claims, volume)
	if err != nil {
		t.Fatal(err)
	}
	return r.Claim
}

func want(t *testing.T, err, target error, what string) {
	t.Helper()
	if target == nil && err != nil || target != nil && !errors.Is(err, target) {
		t.Fatalf("%s: got %v, want %v", what, err, target)
	}
}
