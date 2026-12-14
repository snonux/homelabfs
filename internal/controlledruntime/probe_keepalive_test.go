//go:build linux || freebsd

package controlledruntime

import (
	"crypto/sha256"
	"encoding/json"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/guestbridge"
)

// Task 825 (r35 pre-mortem PM-8, the R33-1 class). OpenSSH sends a
// keepalive after ServerAliveInterval seconds with no data from the server
// and drops the session once ServerAliveCountMax of them went unanswered:
// a pause shorter than interval * count always survives, and a dead server
// is declared lost by interval * (count + 1). The probe's own bound
// (phaseProbeTimeout, 10 s) is what limits a probe; the keepalive must not
// kill one earlier on a guest pause the bound would tolerate.

// keepaliveTolerated is the longest server silence the keepalive survives.
func keepaliveTolerated(interval, count int) time.Duration {
	return time.Duration(interval*count) * time.Second
}

// keepaliveDeclared is when the keepalive declares a silent server lost.
func keepaliveDeclared(interval, count int) time.Duration {
	return time.Duration(interval*(count+1)) * time.Second
}

// argvObserverFixture is liveObserverFixture whose pinned ssh primitive
// records its argv (one JSON array) and then prints o.
func argvObserverFixture(t *testing.T, o installedObservation) (GuestObserver, func() []string) {
	t.Helper()
	dir := t.TempDir()
	file, argvFile := filepath.Join(dir, "kernel-observation.json"), filepath.Join(dir, "argv.json")
	raw, err := canonicalJSON(o)
	require(t, err)
	require(t, os.WriteFile(file, raw, 0600))
	quotedFile, _ := json.Marshal(file)
	quotedArgv, _ := json.Marshal(argvFile)
	script := "#!" + fixturePython(t) + "\nimport sys,json,pathlib\npathlib.Path(" + string(quotedArgv) + ").write_text(json.dumps(sys.argv[1:]))\n" +
		"sys.stdout.write(pathlib.Path(" + string(quotedFile) + ").read_text())\n"
	ssh := filepath.Join(dir, "pinned-ssh-primitive")
	require(t, os.WriteFile(ssh, []byte(script), 0500))
	hosts, key := filepath.Join(dir, "known_hosts"), filepath.Join(dir, "identity")
	require(t, os.WriteFile(hosts, []byte("fixture host"), 0600))
	require(t, os.WriteFile(key, []byte("fixture key"), 0600))
	argv := func() []string {
		data, err := os.ReadFile(argvFile)
		require(t, err)
		var args []string
		require(t, json.Unmarshal(data, &args))
		return args
	}
	return GuestObserver{SSH: ssh, SSHHash: sha256.Sum256([]byte(script)), KnownHosts: hosts, KnownHostsHash: sha256.Sum256([]byte("fixture host")), Identity: key, Host: "guest.test", ManifestHash: sha256.Sum256([]byte("manifest"))}, argv
}

// probeOptions returns the -o options before "--", each name once.
func probeOptions(t *testing.T, argv []string) map[string]string {
	t.Helper()
	options := map[string]string{}
	for _, arg := range argv {
		if arg == "--" {
			break
		}
		if !strings.HasPrefix(arg, "-o") {
			continue
		}
		name, value, ok := strings.Cut(arg[2:], "=")
		if _, seen := options[name]; !ok || seen {
			t.Fatalf("probe option %q is malformed or repeated in %q", arg, argv)
		}
		options[name] = value
	}
	return options
}

// The real observePhase/execProbe argv: the keepalive survives every guest
// pause the probe's 10 s bound would itself survive, and still declares a
// silent server lost within two bounds.
func TestPhaseProbeKeepaliveToleratesPauseInsideBound(t *testing.T) {
	r := newSourceRigProtocol(t, guestbridge.ControlledProtocol())
	observer, argv := argvObserverFixture(t, r.admission.installed)
	r.admission.observer, r.admission.probe = observer, nil
	if err := r.admission.Refresh(t.Context()); err != nil || r.admission.fenced {
		t.Fatalf("refresh through the argv fixture: %v, fenced %v", err, r.admission.fenced)
	}
	options := probeOptions(t, argv())
	interval, err := strconv.Atoi(options["ServerAliveInterval"])
	require(t, err)
	count, err := strconv.Atoi(options["ServerAliveCountMax"])
	require(t, err)
	if interval <= 0 || count <= 0 {
		t.Fatalf("keepalive %d x %d is disabled or invalid", interval, count)
	}
	tolerated := keepaliveTolerated(interval, count)
	// R33-1's drop was a 3 to 6 s pause; zq3-r33's recalls cost up to
	// 6.749 s. Anything up to the bound must reach the bound, not ssh 255.
	for _, pause := range []time.Duration{3 * time.Second, 6 * time.Second, 6749 * time.Millisecond, phaseProbeTimeout - time.Millisecond} {
		if pause >= tolerated {
			t.Errorf("keepalive %d x %d drops a %v pause inside the %v bound", interval, count, pause, phaseProbeTimeout)
		}
	}
	if tolerated < phaseProbeTimeout {
		t.Errorf("keepalive %d x %d tolerates %v, less than the %v bound", interval, count, tolerated, phaseProbeTimeout)
	}
	if declared := keepaliveDeclared(interval, count); declared > 2*phaseProbeTimeout {
		t.Errorf("keepalive %d x %d declares loss only after %v", interval, count, declared)
	}
	// The rest of the transport is unchanged.
	for name, want := range map[string]string{"BatchMode": "yes", "StrictHostKeyChecking": "yes", "GlobalKnownHostsFile": "/dev/null", "IdentitiesOnly": "yes", "ConnectTimeout": "5", "ClearAllForwardings": "yes"} {
		if options[name] != want {
			t.Errorf("probe option %s=%q, want %q", name, options[name], want)
		}
	}
}

// Negative: the arithmetic rejects the old 2 s x 2 (and R33-1's 3 x 1),
// which drop a 6 s pause the 10 s bound would survive.
func TestPhaseProbeKeepaliveArithmeticRejectsShortSettings(t *testing.T) {
	for _, setting := range [][2]int{{2, 2}, {3, 1}} {
		if tolerated := keepaliveTolerated(setting[0], setting[1]); tolerated >= phaseProbeTimeout || tolerated > 6*time.Second {
			t.Errorf("%d x %d tolerates %v", setting[0], setting[1], tolerated)
		}
	}
	if keepaliveDeclared(2, 2) != 6*time.Second {
		t.Fatalf("2 x 2 declares loss at %v, want 6s", keepaliveDeclared(2, 2))
	}
}
