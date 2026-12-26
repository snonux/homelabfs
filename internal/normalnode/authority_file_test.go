package normalnode

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"golang.org/x/sys/unix"
)

// loadWithin calls LoadAuthorityFile and fails if it does not return
// promptly: a bad file must fail closed, never block Start.
func loadWithin(t *testing.T, name string) (bool, error) {
	t.Helper()
	type result struct {
		ok  bool
		err error
	}
	done := make(chan result, 1)
	go func() { _, ok, err := LoadAuthorityFile(name); done <- result{ok, err} }()
	select {
	case r := <-done:
		return r.ok, r.err
	case <-time.After(gcWait): // what is at fault here never ends, so only a loaded machine felt a shorter wait
		t.Fatalf("LoadAuthorityFile(%s) blocked", name)
		return false, nil
	}
}

// The installed authority file must be private exactly as the cluster and
// daemon configuration files are: a regular file of mode exactly 0600, owned
// by the daemon UID, singly linked, opened without following a symlink and
// without blocking.
func TestLoadAuthorityFileRequiresPrivateFile(t *testing.T) {
	cfg, _ := setup(t)
	good := writeAuthority(t, cfg, id(1), 0o600)
	if ok, err := loadWithin(t, good); !ok || err != nil {
		t.Fatalf("private file refused: %v", err)
	}
	for name, make := range badAuthorityFiles(t, cfg, good) {
		t.Run(name, func(t *testing.T) {
			if ok, err := loadWithin(t, make(t)); ok || err == nil {
				t.Fatalf("accepted: ok %v err %v", ok, err)
			}
		})
	}
}

// badAuthorityFiles makes, on demand, each kind of non-private authority file.
func badAuthorityFiles(t *testing.T, cfg Config, good string) map[string]func(*testing.T) string {
	dir := t.TempDir()
	return map[string]func(*testing.T) string{
		"mode 0640": func(t *testing.T) string { return writeAuthority(t, cfg, id(1), 0o640) },
		"setuid 04600": func(t *testing.T) string {
			p := writeAuthority(t, cfg, id(1), 0o600)
			if err := os.Chmod(p, 0o600|os.ModeSetuid); err != nil {
				t.Fatal(err)
			}
			return p
		},
		"hard link": func(t *testing.T) string {
			p := writeAuthority(t, cfg, id(1), 0o600)
			if err := os.Link(p, filepath.Join(dir, "link")); err != nil {
				t.Fatal(err)
			}
			return p
		},
		"symlink": func(t *testing.T) string {
			p := filepath.Join(dir, "symlink")
			if err := os.Symlink(good, p); err != nil {
				t.Fatal(err)
			}
			return p
		},
		"fifo": func(t *testing.T) string {
			p := filepath.Join(dir, "fifo")
			if err := unix.Mkfifo(p, 0o600); err != nil {
				t.Fatal(err)
			}
			return p
		},
		"foreign owner": func(t *testing.T) string {
			if os.Geteuid() != 0 {
				t.Skip("chown to another user needs root; checkPrivate is covered below")
			}
			p := writeAuthority(t, cfg, id(1), 0o600)
			if err := os.Chown(p, 65534, 65534); err != nil {
				t.Fatal(err)
			}
			return p
		},
	}
}

// checkPrivate refuses a foreign owner, extra links and special bits on a
// synthetic stat, so the owner check holds without root.
func TestCheckPrivateStat(t *testing.T) {
	euid := uint32(os.Geteuid())
	base := unix.Stat_t{Mode: unix.S_IFREG | 0o600, Uid: euid, Nlink: 1, Size: 10}
	if err := checkPrivate(base); err != nil {
		t.Fatalf("private stat refused: %v", err)
	}
	for name, mutate := range map[string]func(*unix.Stat_t){
		"foreign owner": func(s *unix.Stat_t) { s.Uid = euid + 1 },
		"nlink 2":       func(s *unix.Stat_t) { s.Nlink = 2 },
		"mode 0640":     func(s *unix.Stat_t) { s.Mode = unix.S_IFREG | 0o640 },
		"setgid":        func(s *unix.Stat_t) { s.Mode = unix.S_IFREG | unix.S_ISGID | 0o600 },
		"sticky":        func(s *unix.Stat_t) { s.Mode = unix.S_IFREG | unix.S_ISVTX | 0o600 },
		"fifo":          func(s *unix.Stat_t) { s.Mode = unix.S_IFIFO | 0o600 },
		"oversized":     func(s *unix.Stat_t) { s.Size = maxAuthorityBytes + 1 },
	} {
		s := base
		mutate(&s)
		if err := checkPrivate(s); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}
