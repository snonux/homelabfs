//go:build linux || freebsd

package controlledruntime

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/guestbridge"
)

// Task r45: the persistent observer channel. The pinned ssh primitive is a
// local process: in mode "serve" it runs the actual channel server
// (probe/channel.py, as the daemon sends it) with a fixture probe in place of
// the installed probe; in the other modes it plays a hostile or broken server.
// Nothing here proves a remote guest, sshd or kernel.

type channelRig struct {
	t                           *testing.T
	dir, observation, mode, key string
	channel                     *observerChannel
	fixture                     installedObservation
}

func channelFixtureObservation() installedObservation {
	return installedObservation{Version: "homelabfs-installed-observation/1", ManifestHash: hashBytes([]byte("manifest")), BootID: testUUID(1).String(), KernelBuildID: strings.Repeat("ab", 20), Modules: map[string]string{}, ABI: physicalContract, Admission: kernelAdmission{Version: "homelabfs-kernel-admission/1", BootID: testUUID(1).String(), ProviderNonce: testUUID(2).String(), PhysicalContract: physicalContract, Protocols: map[string]guestbridge.Protocol{}}}
}

func newChannelRig(t *testing.T) *channelRig {
	t.Helper()
	python := fixturePython(t)
	dir := t.TempDir()
	r := &channelRig{t: t, dir: dir, observation: filepath.Join(dir, "observation"), mode: filepath.Join(dir, "mode"), key: filepath.Join(dir, "identity"), fixture: channelFixtureObservation()}
	r.setObservation(r.fixture)
	r.setMode("serve")
	q := func(s string) string { raw, _ := json.Marshal(s); return string(raw) }
	script := "#!" + python + `
import json, os, pathlib, shlex, sys
args = sys.argv[1:]
with open(` + q(filepath.Join(dir, "ssh.log")) + `, 'a') as log:
    log.write('start\n')
assert '-oStrictHostKeyChecking=yes' in args and '-oBatchMode=yes' in args and 'root@guest.test' in args
for prefix in ['-oUserKnownHostsFile=', '-oIdentityFile=']:
    assert pathlib.Path(next(a[len(prefix):] for a in args if a.startswith(prefix))).read_bytes()
remote = shlex.split(args[-1])
assert remote[:3] == ['python3', '-I', '-c'] and remote[4:] == ['serve'], remote
mode = pathlib.Path(` + q(r.mode) + `).read_text()
if mode == 'hostkey':
    sys.stderr.write('Host key verification failed.\n')
    sys.exit(255)
if mode == 'serve':
    os.execv(` + q(python) + `, [` + q(python) + `, '-I', '-c', remote[3], 'serve'])
def send(text):
    sys.stdout.write(text)
    sys.stdout.flush()
if mode == 'badhello':
    send('{"channel":"homelabfs-observer-channel/0"}\n')
    sys.stdin.read()
    sys.exit(0)
send('{"channel":"homelabfs-observer-channel/1"}\n')
first = None
for line in sys.stdin:
    request = json.loads(line)
    reply = {'nonce': request['nonce'], 'seq': request['seq'], 'observation': pathlib.Path(` + q(r.observation) + `).read_text(), 'work_ns': 1}
    if mode == 'nonce':
        reply['nonce'] = '0' * 64
    if mode == 'seq':
        reply['seq'] += 1
    if mode == 'both':
        reply['error'] = 'ValueError: x'
    text = json.dumps(reply, separators=(',', ':'), sort_keys=True) + '\n'
    if mode == 'replay' and first is not None:
        text = first
    first = first or text
    send(text)
    if mode == 'unsolicited':
        send(text)
    if mode == 'die':
        sys.exit(255)
`
	ssh := filepath.Join(dir, "pinned-ssh-primitive")
	require(t, os.WriteFile(ssh, []byte(script), 0500))
	hosts := filepath.Join(dir, "known_hosts")
	require(t, os.WriteFile(hosts, []byte("fixture host"), 0600))
	require(t, os.WriteFile(r.key, []byte("fixture key"), 0600))
	observer := GuestObserver{SSH: ssh, SSHHash: sha256.Sum256([]byte(script)), KnownHosts: hosts, KnownHostsHash: sha256.Sum256([]byte("fixture host")), Identity: r.key, Host: "guest.test", ManifestHash: sha256.Sum256([]byte("manifest"))}
	r.channel = newObserverChannel(observer)
	// The fixture probe stands in for installed.py: it must be run in phase
	// mode, counts its executions and prints (or raises, or stalls on) the
	// observation file's current content.
	r.channel.probeSource = `import pathlib, sys, time
if sys.argv[1:] != ['phase']:
    raise ValueError('probe invocation')
with open(` + q(filepath.Join(dir, "probe.log")) + `, 'a') as log:
    log.write('run\n')
data = pathlib.Path(` + q(r.observation) + `).read_text()
if data.startswith('RAISE:'):
    raise ValueError(data[6:])
if data == 'STALL':
    time.sleep(60)
sys.stdout.write(data)
`
	t.Cleanup(r.channel.close)
	return r
}

func (r *channelRig) setObservation(o installedObservation) {
	raw, err := canonicalJSON(o)
	require(r.t, err)
	r.setRaw(string(raw))
}
func (r *channelRig) setRaw(text string) {
	require(r.t, os.WriteFile(r.observation, []byte(text), 0600))
}
func (r *channelRig) setMode(mode string) { require(r.t, os.WriteFile(r.mode, []byte(mode), 0600)) }
func (r *channelRig) lines(name string) int {
	data, err := os.ReadFile(filepath.Join(r.dir, name))
	if errors.Is(err, os.ErrNotExist) {
		return 0
	}
	require(r.t, err)
	return strings.Count(string(data), "\n")
}

func (r *channelRig) observe() (installedObservation, error) {
	return r.channel.observe(r.t.Context())
}

// mustRefuse requires a latched refusal and that the channel then stays
// refused without starting another ssh session.
func (r *channelRig) mustRefuse(err error, what string) {
	r.t.Helper()
	if !errors.Is(err, errChannelRefused) || !errors.Is(err, fsapi.Permission) {
		r.t.Fatalf("%s: got %v, want a latched channel refusal", what, err)
	}
	if probe := (*guestbridge.GuestProbeError)(nil); errors.As(err, &probe) || probeDidNotObserve(err) {
		r.t.Fatalf("%s: a refusal must not be retryable: %v", what, err)
	}
	started := r.lines("ssh.log")
	r.setMode("serve")
	r.setObservation(r.fixture)
	if _, again := r.observe(); !errors.Is(again, errChannelRefused) {
		r.t.Fatalf("%s: refused channel answered again: %v", what, again)
	}
	if r.lines("ssh.log") != started {
		r.t.Fatalf("%s: refused channel reopened", what)
	}
}

func mustProbeClass(t *testing.T, err error, reason string) {
	t.Helper()
	var probe *guestbridge.GuestProbeError
	if !errors.As(err, &probe) || probe.Reason != reason {
		t.Fatalf("got %v, want GuestProbeError %s", err, reason)
	}
}

// One session serves many requests, and every request runs the probe again on
// the guest: fresh evidence, no cached answer.
func TestObserverChannelReusesSessionAndProbesFreshEachRequest(t *testing.T) {
	r := newChannelRig(t)
	for i := 1; i <= 3; i++ {
		next := r.fixture
		next.Admission.Observations = []kernelDomainObservation{{Revision: uint64(i), Fence: 1, Phase: "LIVE"}}
		r.setObservation(next)
		got, err := r.observe()
		require(t, err)
		if !sameJSON(got, next) {
			t.Fatalf("request %d: got a stale or changed observation", i)
		}
		if r.lines("probe.log") != i {
			t.Fatalf("request %d: probe ran %d times, want once per request", i, r.lines("probe.log"))
		}
	}
	if r.lines("ssh.log") != 1 || r.channel.opens.Load() != 1 {
		t.Fatalf("ssh sessions %d, opens %d; want one persistent session", r.lines("ssh.log"), r.channel.opens.Load())
	}
	if r.channel.openTime.Load() <= 0 || r.channel.workTime.Load() <= 0 {
		t.Fatal("channel timing not recorded")
	}
}

// A reboot (new boot ID) or any other identity change latches the channel
// refused, even though the observation itself is well formed.
func TestObserverChannelRefusesRebootAndIdentityChange(t *testing.T) {
	for name, change := range map[string]func(*installedObservation){
		"reboot": func(o *installedObservation) {
			o.BootID, o.Admission.BootID = testUUID(9).String(), testUUID(9).String()
		},
		"kernel":         func(o *installedObservation) { o.KernelBuildID = strings.Repeat("cd", 20) },
		"provider nonce": func(o *installedObservation) { o.Admission.ProviderNonce = testUUID(8).String() },
		"modules":        func(o *installedObservation) { o.Modules = map[string]string{"hfs": strings.Repeat("ef", 20)} },
	} {
		t.Run(name, func(t *testing.T) {
			r := newChannelRig(t)
			_, err := r.observe()
			require(t, err)
			changed := r.fixture
			change(&changed)
			r.setObservation(changed)
			_, err = r.observe()
			r.mustRefuse(err, name)
		})
	}
}

// A reboot also ends the session, and the reconnect's first observation must
// still match the channel's pinned identity.
func TestObserverChannelRefusesRebootAcrossReconnect(t *testing.T) {
	r := newChannelRig(t)
	r.setMode("die") // the first reply is the session's last
	_, err := r.observe()
	require(t, err)
	_, err = r.observe()
	mustProbeClass(t, err, guestbridge.GuestProbeSSH)
	r.setMode("serve")
	rebooted := r.fixture
	rebooted.BootID, rebooted.Admission.BootID = testUUID(9).String(), testUUID(9).String()
	r.setObservation(rebooted)
	_, err = r.observe()
	r.mustRefuse(err, "reboot across reconnect")
}

// The pinned host side: a changed known-hosts file, ssh executable or
// identity file refuses before any request goes out; a changed guest host
// key refuses at the reconnect (strict host-key checking) as ssh's failure.
func TestObserverChannelRefusesHostKeyAndPinChanges(t *testing.T) {
	t.Run("known hosts", func(t *testing.T) {
		r := newChannelRig(t)
		_, err := r.observe()
		require(t, err)
		require(t, os.WriteFile(r.channel.observer.KnownHosts, []byte("other host key"), 0600))
		_, err = r.observe()
		r.mustRefuse(err, "known hosts")
	})
	t.Run("identity file", func(t *testing.T) {
		r := newChannelRig(t)
		_, err := r.observe()
		require(t, err)
		require(t, os.WriteFile(r.key, []byte("other key"), 0600))
		_, err = r.observe()
		r.mustRefuse(err, "identity file")
	})
	t.Run("guest host key at reconnect", func(t *testing.T) {
		r := newChannelRig(t)
		r.setMode("hostkey")
		_, err := r.observe()
		mustProbeClass(t, err, guestbridge.GuestProbeSSH)
		if r.channel.session != nil || r.channel.opens.Load() != 0 {
			t.Fatal("refused host key left a session")
		}
	})
}

// A silent guest ends the session at the bound as TIMEOUT; the killed
// session's late answer can never reach a later request.
func TestObserverChannelTimeoutEndsSession(t *testing.T) {
	r := newChannelRig(t)
	_, err := r.observe()
	require(t, err)
	r.setRaw("STALL")
	ctx, cancel := context.WithTimeout(t.Context(), 500*time.Millisecond)
	defer cancel()
	began := time.Now()
	_, err = r.channel.observe(ctx)
	mustProbeClass(t, err, guestbridge.GuestProbeTimeout)
	if took := time.Since(began); took > 5*time.Second {
		t.Fatalf("timeout took %v", took)
	}
	if r.channel.session != nil {
		t.Fatal("timed-out session kept")
	}
	r.setObservation(r.fixture)
	got, err := r.observe()
	require(t, err)
	if !sameJSON(got, r.fixture) || r.lines("ssh.log") != 2 {
		t.Fatal("no fresh session after the timeout")
	}
}

// Replies not bound to this request: another nonce, another sequence number,
// a replayed earlier reply, an unsolicited extra line, a bad hello or a
// malformed envelope. Each latches the channel refused.
func TestObserverChannelRefusesStaleReplayedOrMismatchedReplies(t *testing.T) {
	for _, mode := range []string{"nonce", "seq", "replay", "unsolicited", "badhello", "both"} {
		t.Run(mode, func(t *testing.T) {
			r := newChannelRig(t)
			r.setMode(mode)
			_, err := r.observe()
			if mode == "replay" || mode == "unsolicited" {
				require(t, err) // the first reply is genuine
				_, err = r.observe()
			}
			r.mustRefuse(err, mode)
		})
	}
	t.Run("manifest", func(t *testing.T) {
		r := newChannelRig(t)
		other := r.fixture
		other.ManifestHash = hashBytes([]byte("other manifest"))
		r.setObservation(other)
		_, err := r.observe()
		r.mustRefuse(err, "manifest")
	})
}

// A probe that raises on the guest fails with the one-shot probe's classes
// (UNSTABLE is retried once by cy4, REFUSED fences) and ends the session.
func TestObserverChannelProbeFailureKeepsOneShotClasses(t *testing.T) {
	r := newChannelRig(t)
	r.setRaw("RAISE:unstable observation")
	_, err := r.observe()
	mustProbeClass(t, err, guestbridge.GuestProbeUnstable)
	if !probeDidNotObserve(err) || r.channel.session != nil {
		t.Fatal("unstable observation not retryable or session kept")
	}
	r.setRaw("RAISE:running kernel mismatch")
	_, err = r.observe()
	mustProbeClass(t, err, guestbridge.GuestProbeRefused)
	r.setObservation(r.fixture)
	_, err = r.observe()
	require(t, err)
}

// The server itself refuses a request that does not follow the contract
// (sequence, nonce shape, repeated nonce), ending the session.
func TestObserverChannelServerRefusesMalformedRequests(t *testing.T) {
	r := newChannelRig(t)
	_, err := r.observe()
	require(t, err)
	for _, request := range []string{
		`{"nonce":"` + strings.Repeat("a", 64) + `","seq":1}` + "\n", // sequence went back
		`{"nonce":"` + strings.Repeat("a", 63) + `","seq":2}` + "\n", // short nonce
	} {
		r.channel.mu.Lock()
		if r.channel.session == nil {
			require(t, r.channel.open(t.Context()))
			r.channel.seq = 1
		}
		s := r.channel.session
		_, err = s.stdin.Write([]byte(request))
		require(t, err)
		select {
		case line := <-s.lines:
			if line.err == nil {
				t.Fatalf("server answered %q with %q", request, line.raw)
			}
		case <-time.After(10 * time.Second):
			t.Fatalf("server kept the session after %q", request)
		}
		_ = r.channel.closeSession(true) // the server's refusal exit status
		r.channel.mu.Unlock()
	}
}

// Fencing the admission ends its channel for good.
func TestObserverChannelClosedWhenAdmissionFences(t *testing.T) {
	r := newChannelRig(t)
	_, err := r.observe()
	require(t, err)
	a := &Admission{channel: r.channel, observer: r.channel.observer}
	a.mu.Lock()
	err = a.commit(installedObservation{}, fsapi.Stale, time.Now())
	a.mu.Unlock()
	if !errors.Is(err, fsapi.Stale) || !a.fenced {
		t.Fatalf("commit failure did not fence: %v", err)
	}
	if r.channel.session != nil {
		t.Fatal("fence left the channel's session open")
	}
	_, err = r.observe()
	r.mustRefuse(err, "fenced admission")
}

// Default off: without the configuration key the admission has no channel and
// every phase probe is the historical one-shot command; the configuration and
// evidence keep their bytes.
func TestObserverChannelDefaultOff(t *testing.T) {
	observer, argv := argvObserverFixture(t, channelFixtureObservation())
	a := &Admission{observer: observer}
	if a.channel != nil {
		t.Fatal("channel on by default")
	}
	_, err := a.runPhaseProbe(t.Context())
	require(t, err)
	args := argv()
	if remote := args[len(args)-1]; !strings.HasSuffix(remote, "' phase") || strings.Contains(remote, "homelabfs-observer-channel") {
		t.Fatalf("default probe is not the one-shot phase command: %q", remote)
	}
	if want := append(sshProbeOptions(""), "--", "root@guest.test"); len(args) != len(want)+1 {
		t.Fatalf("one-shot argv changed: %q", args)
	}
	raw, err := json.Marshal(RuntimeConfig{})
	require(t, err)
	if strings.Contains(string(raw), "ObserverChannel") {
		t.Fatalf("default configuration names the channel: %s", raw)
	}
	var on RuntimeConfig
	require(t, decodeRuntimeJSON([]byte(`{"ObserverChannel":true}`), &on))
	if !on.ObserverChannel {
		t.Fatal("configuration key not decoded")
	}
	raw, err = json.Marshal(admissionEvidence{})
	require(t, err)
	if strings.Contains(string(raw), "channel_") {
		t.Fatalf("default evidence names the channel: %s", raw)
	}
}

// The actual installed probe runs unchanged inside the actual channel server,
// request after request: only the guest root is redirected to local files, as
// in TestActualInstalledProbeReadsCompleteLocalArtifactPrimitives. A module
// changed between two requests is measured by the second one.
func TestObserverChannelRunsActualInstalledProbe(t *testing.T) {
	r := newChannelRig(t)
	root := t.TempDir()
	write := func(name string, data []byte) {
		t.Helper()
		name = filepath.Join(root, name)
		require(t, os.MkdirAll(filepath.Dir(name), 0700))
		require(t, os.WriteFile(name, data, 0600))
	}
	buildID := strings.Repeat("ab", 20)
	note := make([]byte, 36)
	note[0], note[4], note[8] = 4, 20, 3
	copy(note[12:], "GNU\x00")
	for i := 16; i < len(note); i++ {
		note[i] = 0xab
	}
	write("sys/kernel/notes", note)
	write("sys/module/hfs_provider/notes/.note.gnu.build-id", note)
	write("proc/modules", []byte("hfs_provider 100 0 - Live 0x0\n"))
	write("proc/sys/kernel/random/boot_id", []byte(testUUID(1).String()+"\n"))
	manifest, err := canonicalJSON(map[string]any{"version": "homelabfs-installed-artifacts/1", "kernel": map[string]any{"path": "/boot/kernel", "sha256": hashBytes([]byte("k")), "build_id": buildID}, "modules": map[string]any{"hfs_provider": map[string]any{"path": "/lib/modules/hfs_provider.ko", "sha256": hashBytes([]byte("m")), "build_id": buildID}}, "abi": physicalContract})
	require(t, err)
	write("etc/homelabfs/installed-admission-v1.json", manifest)
	admission, err := canonicalJSON(kernelAdmission{Version: "homelabfs-kernel-admission/1", BootID: testUUID(1).String(), ProviderNonce: testUUID(2).String(), PhysicalContract: physicalContract, Protocols: map[string]guestbridge.Protocol{}})
	require(t, err)
	write("sys/kernel/homelabfs/admission_v1", admission)
	quotedRoot, _ := json.Marshal(root)
	source, _ := json.Marshal(installedProbe)
	// Patch once per server process (the server executes this per request).
	r.channel.probeSource = "import builtins,os,types\nif not hasattr(builtins,'_hfs_open'):\n root=" + string(quotedRoot) + "\n builtins._hfs_open,real_stat=builtins.open,os.stat\n mapped=lambda p: root+str(p) if str(p).startswith('/') else p\n builtins.open=lambda p,*a,**k: builtins._hfs_open(mapped(p),*a,**k)\n os.stat=lambda p,*a,**k: (lambda s: types.SimpleNamespace(st_mode=s.st_mode,st_uid=0,st_size=s.st_size))(real_stat(mapped(p),*a,**k))\n os.geteuid=lambda:0\nexec(" + string(source) + ")\n"
	r.channel.observer.ManifestHash = sha256.Sum256(manifest)
	for i := 0; i < 2; i++ {
		got, err := r.observe()
		require(t, err)
		if got.ManifestHash != hashBytes(manifest) || got.Modules["hfs_provider"] != buildID || got.BootID != testUUID(1).String() {
			t.Fatalf("request %d lost the actual measurements", i)
		}
	}
	note[len(note)-1] ^= 1
	write("sys/module/hfs_provider/notes/.note.gnu.build-id", note)
	_, err = r.observe()
	mustProbeClass(t, err, guestbridge.GuestProbeRefused)
	if r.lines("ssh.log") != 1 {
		t.Fatal("requests did not share one session")
	}
}
