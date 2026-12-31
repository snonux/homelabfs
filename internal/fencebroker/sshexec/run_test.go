package sshexec

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/sha256"
	"crypto/x509"
	"encoding/hex"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/fencebroker"
	"git.buetow.org/homelabfs/internal/fencebroker/brokerend"
	"git.buetow.org/homelabfs/internal/fencebroker/brokerrun"
	"git.buetow.org/homelabfs/internal/fencebroker/codec"
	"git.buetow.org/homelabfs/internal/fencebroker/collateral"
	"git.buetow.org/homelabfs/internal/fencebroker/filestore"
	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/recovery/exclusion"
	"git.buetow.org/homelabfs/internal/recovery/exclusion/approvals"
	"git.buetow.org/homelabfs/internal/recovery/exclusion/brokerfiles"
	"git.buetow.org/homelabfs/internal/transport"
)

const (
	volumeUUID  = "61111111-2222-4333-8444-555555555550"
	runUUID     = "71111111-2222-4333-8444-555555555550"
	attemptUUID = "81111111-2222-4333-8444-555555555550"
)

// runFixture is the simulated host with all files of one stop, made by the commands themselves.
type runFixture struct {
	t    *testing.T
	h    *host
	c    cli
	out  *bytes.Buffer
	dir  string
	args []string // of broker-run, with -approvals and -apply as the last three
	key  ed25519.PrivateKey
	list []byte
	node exclusion.Broker
	raw  []byte // the request
}

func (f *runFixture) put(name string, raw []byte) string {
	f.t.Helper()
	name = filepath.Join(f.dir, name)
	if err := os.WriteFile(name, raw, 0o600); err != nil {
		f.t.Fatal(err)
	}
	return name
}

func parsed(t *testing.T, s string) record.UUID {
	t.Helper()
	id, err := fsapi.ParseUUID(s)
	if err != nil {
		t.Fatal(err)
	}
	return record.UUID(id)
}

func newRunFixture(t *testing.T) *runFixture {
	t.Helper()
	h := newHost(t)
	h.install(testGuard)
	e := h.enrol()
	f := &runFixture{t: t, h: h, out: &bytes.Buffer{}, dir: t.TempDir(), key: ed25519.NewKeyFromSeed(make([]byte, 32))}
	boot, err := hexUUID(e.Guests[0].Boot)
	if err != nil {
		t.Fatal(err)
	}
	f.c = cli{out: f.out, clock: &fastClock{}, read: filestore.ReadUnprivileged, file: filestore.ReadFileUnprivileged, folder: filestore.CheckFolderUnprivileged, found: func(inventory, clusterFile string) collateral.Source {
		return collateral.NewForTest(inventory, clusterFile, filestore.ReadFileUnprivileged)
	},
		synced: func() error { return nil }, kernel: func() (fencebroker.Kernel, error) { return fencebroker.Kernel{Host: record.Hash{1}, Boot: boot}, nil },
		open: func(dir, copyDir string) (brokerend.Store, error) {
			return filestore.OpenCopiedUnprivileged(dir, copyDir)
		},
		local: func(c fencebroker.Clock, e Enrolment) (brokerrun.Host, error) { return newExecutor(h.client, c, e) },
		down:  func(ctx context.Context, t codec.EnrolledTarget) error { return isDown(ctx, h.client, t) }}
	if f.list, err = e.Allowlist([32]byte(f.key.Public().(ed25519.PublicKey))); err != nil {
		t.Fatal(err)
	}
	der, err := x509.MarshalPKCS8PrivateKey(f.key)
	if err != nil {
		t.Fatal(err)
	}
	for _, d := range []string{"store", "store/ops", "store/guard", "store/attest", "store/audit", "store/key", "copy", "copy/guard", "calls", "approvals", "node"} {
		if err := os.Mkdir(filepath.Join(f.dir, d), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	allow := f.put("store/"+fencebroker.AllowlistPath, f.list)
	f.put("copy/"+fencebroker.AllowlistPath, f.list)
	f.put("store/key/attest.ed25519", pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: der}))
	enrolment, err := e.Encode()
	if err != nil {
		t.Fatal(err)
	}
	static := fmt.Appendf(nil, `{"format_version":1,"cluster_id":%q,"registry_revision":1,"nodes":[{"node_id":%q,"admission":"admitted","replication_addresses":["192.0.2.1"]}],"volumes":[]}`, clusterUUID, nodeUUID)
	sum := sha256.Sum256(static)
	said, err := collateral.Statement{StatedBy: "tester", VM: vmUUID, Guest: collateral.Guest{Node: nodeUUID, Incarnation: incarnation, Launch: launchUUID, ClusterSHA256: hex.EncodeToString(sum[:]), LoadedClusterSHA256: hex.EncodeToString(sum[:]),
		AllOriginVolumes: []string{volumeUUID}, Complete: true}}.Encode()
	if err != nil {
		t.Fatal(err)
	}
	at := func(name string) string { return filepath.Join(f.dir, name) }
	cluster := f.put("cluster.json", static)
	f.does("inventory", "-run", runUUID, "-allowlist", allow, "-cluster", cluster, "-statement", f.put("guest0.json", said), "-out", at("inventory.json"))
	f.does("plan", "-run", runUUID, "-attempt", attemptUUID, "-allowlist", allow, "-cluster", cluster, "-inventory", at("inventory.json"), "-out", at("plans.json"))
	f.args = []string{"broker-run", "-store", at("store"), "-copy", at("copy"), "-plans", at("plans.json"), "-enrolment", f.put("enrolment.json", enrolment), "-inventory", at("inventory.json"), "-cluster", cluster,
		"-calls", at("calls"), "-approvals", at("approvals"), "-apply"}
	if f.node, err = brokerfiles.NewClient(t.Context(), at("calls"), transport.WallClock()); err != nil {
		t.Fatal(err)
	}
	f.approves()
	return f
}

func (f *runFixture) does(args ...string) {
	f.t.Helper()
	if err := f.c.run(f.t.Context(), args); err != nil {
		f.t.Fatal(err)
	}
}

// approves is the person who read what "plan" printed, and the node that asks for the stop under that approval.
func (f *runFixture) approves() {
	f.t.Helper()
	for _, s := range []string{"hfs-test0, VM " + vmUUID + ": a stop of it ends", "  sequencer " + volumeUUID, "  partner " + volumeUUID, "  replica " + volumeUUID} {
		if !strings.Contains(f.out.String(), s) {
			f.t.Fatalf("the plan does not show %q:\n%s", s, f.out)
		}
	}
	at := regexp.MustCompile(`for the approval: ("run":"` + runUUID + `","plan_sha256":"([0-9a-f]{64})")`).FindStringSubmatch(f.out.String())
	if at == nil {
		f.t.Fatal(f.out)
	}
	f.out.Reset()
	target := codec.Target{VM: parsed(f.t, vmUUID), Launch: codec.NodeLaunch{Node: parsed(f.t, nodeUUID), Incarnation: parsed(f.t, incarnation), Launch: parsed(f.t, launchUUID)}}
	is, err := json.Marshal(approvals.TargetOf(target))
	if err != nil {
		f.t.Fatal(err)
	}
	paper := fmt.Appendf(nil, `{"version":1,"attempt":%q,"number":1,%s,"target":%s}`, attemptUUID, at[1], is)
	attempt := parsed(f.t, attemptUUID)
	p, err := approvals.Read(paper, attempt, 1)
	if err != nil {
		f.t.Fatal(err)
	}
	f.put("approvals/"+approvals.FileName(attempt, 1), paper)
	id := func(n byte) record.UUID { return record.UUID{0: 1, 15: n} }
	old := record.Authority{Volume: parsed(f.t, volumeUUID), Generation: id(1), Configuration: id(2), Epoch: 4, Owner: target.Launch.Node, Partner: id(3), Members: []record.UUID{id(3), id(4), target.Launch.Node},
		CoordinatorTerm: 7, OwnerIncarnation: id(5), PartnerIncarnation: id(6)}
	next := old
	next.Epoch, next.CoordinatorTerm = 5, 8
	if f.raw, err = codec.EncodeRequest(codec.Request{Form: codec.Form1, Run: p.Run, PolicySHA256: codec.PolicyDigest(), AllowlistSHA256: sha256.Sum256(f.list), Recovery: attempt, Target: target,
		Form1:              codec.Form1Binding{PlanSHA256: p.Plan, Predecessors: []record.Authority{old}, Successors: []record.Authority{next}},
		ServingGenerations: []record.UUID{id(7)}, Nonce: record.Hash{1}, Authorization: p.Authorization}); err != nil {
		f.t.Fatal(err)
	}
	if _, err := f.submits(); !errors.Is(err, exclusion.ErrStillAsked) {
		f.t.Fatal(err)
	}
}

func (f *runFixture) submits() (exclusion.Result, error) {
	ctx, cancel := context.WithTimeout(f.t.Context(), 20*time.Millisecond)
	defer cancel()
	return f.node.Submit(ctx, f.raw)
}

// The command with every file of one stop, over the real helper on a simulated host: it watches the guest, stops it once, and the node gets the proof.
func TestBrokerRunCommand(t *testing.T) {
	t.Parallel()
	f := newRunFixture(t)
	if err := f.c.run(t.Context(), f.args); err != nil {
		t.Fatalf("%v\n%s", err, f.out)
	}
	r, err := f.submits()
	if err != nil || r.Unknown {
		t.Fatalf("%+v, %v\n%s", r, err, f.out)
	}
	if a, err := codec.OpenAttestation(r.Attestation, f.key.Public().(ed25519.PublicKey)); err != nil || !bytes.Equal(a.Body.Request, f.raw) {
		t.Error("no proof of this request: ", err)
	}
	if got := f.h.get("calls"); got != "vm stop hfs-test0\n" {
		t.Errorf("calls %q", got)
	}
	f.out.Reset()
	if err := f.c.run(t.Context(), f.args); err != nil || f.out.String() != "nothing is open, and nothing is asked\n" {
		t.Errorf("again: %v\n%s", err, f.out)
	}
}

// Off by default: without -apply nothing is read, and without -approvals no guest is stopped. The same for every wrong call.
func TestBrokerRunRefuses(t *testing.T) {
	t.Parallel()
	f := newRunFixture(t)
	last := len(f.args) - 1
	with := func(i int, s string) []string {
		a := append([]string{}, f.args...)
		a[i] = s
		return a
	}
	files := 0
	file := f.c.file
	f.c.file = func(name string) ([]byte, error) { files++; return file(name) }
	for say, args := range map[string][]string{
		"does nothing without -apply": f.args[:last],
		"usage":                       f.args[:last-4],
		"names hfs-test1":             with(6, "/x/hfs-test1.json"),
		"broker-run -store":           append(append([]string{}, f.args...), "-end-unproven", "x"),
	} {
		if err := f.c.run(t.Context(), args); err == nil || !strings.Contains(err.Error(), say) || files != 0 {
			t.Errorf("%s: %v, %d files", say, err, files)
		}
	}
	f.c.file = file
	if err := f.c.run(t.Context(), append(append([]string{}, f.args[:last-2]...), "-apply")); err == nil || !strings.Contains(err.Error(), "no folder of approvals") {
		t.Errorf("without approvals: %v", err)
	}
	other := testEnrolment()
	other.HelperSHA256 = HelperSHA256()
	raw, err := other.Encode()
	if err != nil {
		t.Fatal(err)
	}
	if err := f.c.run(t.Context(), with(8, f.put("other.json", raw))); err == nil || !strings.Contains(err.Error(), "not of the guests in the allowlist") {
		t.Errorf("another enrolment: %v", err)
	}
	for _, name := range []string{"approvals", "calls", "calls/ask", "calls/answer"} {
		at := filepath.Join(f.dir, name)
		if err := os.Chmod(at, 0o722); err != nil { //nolint:gosec // the point of the test
			t.Fatal(err)
		}
		if err := f.c.run(t.Context(), f.args); !errors.Is(err, filestore.ErrUnsafe) {
			t.Errorf("%s that others can write: %v", name, err)
		}
		if err := os.Chmod(at, 0o700); err != nil { //nolint:gosec // a folder
			t.Fatal(err)
		}
	}
	f.h.wantNoStop()
	if _, err := os.Stat(filepath.Join(f.h.dir, "root/launch", strings.ReplaceAll(launchUUID, "-", ""))); !errors.Is(err, os.ErrNotExist) {
		t.Error("the guest is watched: ", err)
	}
}
