package fsservice

import (
	"errors"
	"strings"
	"testing"

	"git.buetow.org/homelabfs/internal/fsapi"
)

// TestTrimRefusesProtocol (task rc5): the service trims only in the local
// validation profile. A Protocol beside it, or in its place, is refused before
// anything is opened.
func TestTrimRefusesProtocol(t *testing.T) {
	for name, set := range map[string]func(*Config){
		"instead of the profile": func(c *Config) {
			c.Validation, c.Protocol, c.Permissions = nil, &contractProtocol{}, struct{ PermissionPolicy }{}
		},
		"beside the profile": func(c *Config) { c.Protocol = &contractProtocol{} },
	} {
		f := setup(t, "sim")
		trimOn(&f.c)
		f.c.Reclamation = nil
		set(&f.c)
		if s, err := New(t.Context(), f.c); err == nil {
			_ = s.Close()
			t.Errorf("%s: served", name)
		} else if name == "instead of the profile" && !strings.Contains(err.Error(), "Storage.Trim and replication exclude each other") {
			t.Errorf("%s: %v", name, err)
		} else if !errors.Is(err, fsapi.Invalid) {
			t.Errorf("%s: %v", name, err)
		}
	}
}

// TestControlledRefusesTrimmedVolume: with Trim off again the journal of a
// trimmed volume is still not complete (K9).
func TestControlledRefusesTrimmedVolume(t *testing.T) {
	l := flooredVolume(t, false, func(*Config) {})
	if err := l.f.service.refuseTrimmed(); !errors.Is(err, fsapi.Unavailable) || !strings.Contains(err.Error(), "this one was trimmed") {
		t.Fatal(err)
	}
}
