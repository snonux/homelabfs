//go:build linux

package csicommand

import (
	"bytes"
	"crypto"
	"crypto/x509"
	"errors"
	"strings"
	"testing"

	"git.buetow.org/homelabfs/internal/csihostapi"
)

// Opaque synthetic identities. Equality is by value, even across allocations,
// and the underlying values cannot be used directly as map keys.
type reviewZB5Identity []byte

func (k reviewZB5Identity) Equal(other crypto.PublicKey) bool {
	id, ok := other.(reviewZB5Identity)
	return ok && bytes.Equal(k, id)
}

func TestReviewZB5CAFullList(t *testing.T) {
	for duplicate := range maxAPIs - 1 {
		calls := 0
		open := nodeConfig{distinctServerCAs: true}.checkedClient(func(csihostapi.ClientConfig) (*csihostapi.Client, error) {
			calls++
			return &csihostapi.Client{}, nil
		})
		for i := range maxAPIs {
			id := i
			if i == maxAPIs-1 {
				id = duplicate
			}
			ca := &x509.Certificate{PublicKey: reviewZB5Identity{byte(id)}, IsCA: true}
			got, err := open(csihostapi.ClientConfig{ServerCA: ca})
			if i != maxAPIs-1 {
				if err != nil || got == nil {
					t.Fatalf("volume %d: %v", i, err)
				}
			} else if err == nil || got != nil || calls != maxAPIs-1 {
				t.Fatalf("last volume repeats %d: %v, %d calls", duplicate, err, calls)
			}
		}
	}
}

func TestReviewZB5CAConstructor(t *testing.T) {
	calls := 0
	stopped := errors.New("client refused")
	open := nodeConfig{distinctServerCAs: true}.checkedClient(func(csihostapi.ClientConfig) (*csihostapi.Client, error) {
		calls++
		return nil, stopped
	})
	for _, ca := range []*x509.Certificate{
		{PublicKey: reviewZB5Identity{1}},
		{PublicKey: struct{}{}, IsCA: true},
	} {
		if got, err := open(csihostapi.ClientConfig{ServerCA: ca}); err == nil || got != nil || calls != 0 {
			t.Fatalf("unexpected constructor: %v, %d calls", err, calls)
		}
	}
	ca := &x509.Certificate{PublicKey: reviewZB5Identity{1}, IsCA: true}
	if got, err := open(csihostapi.ClientConfig{ServerCA: ca}); !errors.Is(err, stopped) || got != nil || calls != 1 {
		t.Fatalf("constructor result: %v, %d calls", err, calls)
	}
}

func TestReviewZB5CASettings(t *testing.T) {
	for _, setting := range []string{"false", "null", `"true"`, `true,"distinct_server_cas":true`} {
		raw := strings.Replace(severalNodes, several, several+`,"distinct_server_cas":`+setting, 1)
		if _, err := loadNodes(file(t, raw)); err == nil {
			t.Fatalf("noncanonical option %s", setting)
		}
	}
	// All entries are checked, including the second worker even though the
	// first has a valid multi-volume entry and would be the one selected.
	raw := strings.Replace(severalNodes, `"worker": "worker-b", "host_api": "10.9.0.2:7443"`,
		`"worker": "worker-b", "host_apis":[{"volume":"`+volume+`","host_api":"10.9.0.2:7443"}],"distinct_server_cas":true`, 1)
	_, err := loadNodes(file(t, raw))
	wantError(t, err, "distinct_server_cas")
}
