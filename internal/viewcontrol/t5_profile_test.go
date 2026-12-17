package viewcontrol

import (
	"bytes"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"sort"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	bolt "go.etcd.io/bbolt"
)

// T5 speed profile (task b45 Part A). A TEST-ONLY wrapper around task 945's
// T5 scale workload (t5_scale_test.go) that counts, without any product
// change, where the rig's time per mapped page goes:
//
//   - saves: Controller.save calls, counted through the existing
//     "state-protected" failpoint, which save reaches only after its bbolt
//     update committed;
//   - bytes per save: the committed ledger value's length, read back from
//     bbolt inside that failpoint (no extra marshal), and the same plus
//     every stored cut value (task c45), the bytes LedgerBytes bounds;
//   - bbolt's own TxStats deltas: pages allocated, write calls and WriteTime
//     (pwrite of the dirty pages plus both fdatasyncs of each commit);
//   - a timed re-encode of the ledger on every 16th save, as a sample of
//     save's own encode cost (subtracted from the reported wall time);
//   - each rig request's host time from issue to reply, by op (VIEW_ACK by
//     recall phase), with the saves it caused;
//   - process CPU (getrusage user+sys) against wall time, and /proc/self/io
//     wchar (bytes passed to write syscalls) where Linux has it.
//
// It is opt-in: HFS_T5_PROFILE=1. HFS_T5_PAGES (default 64) sets the pages,
// HFS_T5_PAYLOAD (default 4 MiB) the file size the canary is ftruncated to,
// and HFS_T5_NOSYNC=1 sets the controller's bbolt NoSync for the run, to
// split fsync time from the rest. NoSync is a measurement knob of this test
// only; it is not a proposed product setting.
//
// Times are the in-process rig on a development host, NOT lab times.
func TestT5SpeedProfile(t *testing.T) {
	if os.Getenv("HFS_T5_PROFILE") != "1" {
		t.Skip("opt-in profile: HFS_T5_PROFILE=1 (task b45)")
	}
	pages := envInt(t, "HFS_T5_PAGES", 64)
	payload := envInt(t, "HFS_T5_PAYLOAD", t5Payload)
	if pages < 1 || payload < 4096 || payload > t5Payload || pages*4096 > payload {
		t.Fatalf("pages %d do not fit payload %d (at most %d)", pages, payload, t5Payload)
	}
	s := newT5Scale(t)
	c := s.r.controller
	if os.Getenv("HFS_T5_NOSYNC") == "1" {
		c.db.NoSync = true
	}
	// save runs under c.mu, so the failpoint may read c.state directly.
	p := &t5Probe{db: c.db, ops: map[string]*t5OpStat{}, encode: func() (int, error) { raw, err := c.rawState(); return len(raw), err }}
	c.config.Failpoint = p.failpoint
	s.r.observeExecute = p.observeExecute
	s.setupSize(payload)
	// The canary must really have the requested size: the source cut holds
	// one length-prefixed payload, the ftruncated file (t5Source).
	if got := s.sourceSplit().payload; got != payload+8 {
		t.Fatalf("canary payload in the source cut is %d B, want %d (+8 length prefix)", got, payload)
	}

	p.reset()
	started, cpu, io := time.Now(), processCPU(), processWchar()
	for first := 0; first < pages; first += s.batch {
		s.round(first, min(s.batch, pages-first))
	}
	s.retireClaims(0)
	run := t5Run{pages: pages, payload: payload, nosync: c.db.NoSync, wall: time.Since(started) - p.sample, cpu: processCPU() - cpu, wchar: processWchar() - io, stats: c.db.Stats().TxStats, recalls: s.x.recalls}
	s.readBack(pages)
	for _, line := range p.report(run) {
		t.Log(line)
	}
	if err := p.check(pages); err != nil {
		t.Fatal(err)
	}
}

// t5Run is what one profile run measured outside the probe.
type t5Run struct {
	pages, payload, recalls int
	nosync                  bool
	wall, cpu               time.Duration
	wchar                   int64
	stats                   bolt.TxStats
}

// report renders the profile lines of run (rig times, NOT lab times).
func (p *t5Probe) report(run t5Run) []string {
	n := max(p.saves, 1)
	marshal := p.sample / time.Duration(max(p.sampled, 1))
	write := run.stats.GetWriteTime() - p.base.GetWriteTime()
	lines := []string{
		fmt.Sprintf("T5 profile (rig, NOT a lab time): pages %d, payload %d B, nosync %v, wall %.2f s (%.1f ms per page), process CPU %.2f s (%.2f x wall)",
			run.pages, run.payload, run.nosync, run.wall.Seconds(), ms(run.wall)/float64(run.pages), run.cpu.Seconds(), run.cpu.Seconds()/run.wall.Seconds()),
		fmt.Sprintf("T5 saves: %d (%.2f per page), ledger value per save: mean %d B, min %d, max %d; counted with stored cuts: mean %d B, max %d; bbolt per save: %d B pages allocated, %.1f write calls; bytes saved total %.1f MB, process wchar %.1f MB",
			p.saves, float64(p.saves)/float64(run.pages), p.bytes/n, p.minBytes, p.maxBytes, p.counted/n, p.maxCounted, (run.stats.GetPageAlloc()-p.base.GetPageAlloc())/int64(n), float64(run.stats.GetWrite()-p.base.GetWrite())/float64(n), float64(p.bytes)/1e6, float64(run.wchar)/1e6),
		fmt.Sprintf("T5 save cost: bbolt write+fdatasync %.2f s (%.1f ms per save, %.0f%% of wall); ledger encode sampled on %d saves: %.1f ms per save (mean %d B), times %d saves = %.2f s (%.0f%% of wall)",
			write.Seconds(), ms(write)/float64(n), 100*write.Seconds()/run.wall.Seconds(), p.sampled, ms(marshal), p.sampleBytes/max(p.sampled, 1), p.saves, marshal.Seconds()*float64(p.saves), 100*marshal.Seconds()*float64(p.saves)/run.wall.Seconds()),
	}
	return append(lines, p.opLines(run.recalls)...)
}

// check fails a run whose probe counted no saves or missed requests.
func (p *t5Probe) check(pages int) error {
	if p.saves == 0 || p.bytes == 0 {
		return fmt.Errorf("the failpoint counted no saves")
	}
	if drains := p.ops["CALL DRAIN_WRITE"]; len(p.ops) == 0 || drains == nil || drains.n != pages {
		return fmt.Errorf("the op table missed requests: %d ops, DRAIN_WRITE %+v, want %d", len(p.ops), drains, pages)
	}
	return nil
}

// t5Probe counts Controller.save through its "state-protected" failpoint.
type t5Probe struct {
	db                 *bolt.DB
	saves, bytes       int
	minBytes, maxBytes int
	// counted and maxCounted add the stored cut values (task c45) to the
	// ledger value: what LedgerBytes bounds.
	counted, maxCounted int
	base                bolt.TxStats
	counting            bool
	// ops holds each guest request's count, host time and the saves it
	// caused, keyed by op (VIEW_ACK by phase, CALL by intent opcode).
	ops        map[string]*t5OpStat
	attributed int
	// sample is the time of re-encoding the ledger on every 16th save, as
	// a sample of save's own encode (rawState) cost; it is subtracted from
	// the reported wall time (the op times include it).
	sample               time.Duration
	sampled, sampleBytes int
	encode               func() (int, error)
}

type t5OpStat struct {
	n, saves  int
	took, max time.Duration
}

func (p *t5Probe) reset() {
	p.saves, p.bytes, p.minBytes, p.maxBytes, p.base, p.counting = 0, 0, 0, 0, p.db.Stats().TxStats, true
	p.counted, p.maxCounted = 0, 0
	p.ops, p.attributed, p.sample, p.sampled, p.sampleBytes = map[string]*t5OpStat{}, 0, 0, 0, 0
}

// observeExecute times one rig request from issue to reply. The rig's guest
// is modelled in-process and answers at once, so this is the host's own
// handling time of the request (no guest or transport delay). Ops run one
// at a time, so the saves since the previous request are this one's.
func (p *t5Probe) observeExecute(_ int, op string, payload []byte, took time.Duration) {
	if !p.counting {
		return
	}
	key := op
	var body struct {
		Phase  string
		Intent struct{ Opcode string }
	}
	if json.Unmarshal(payload, &body) == nil {
		switch {
		case op == "VIEW_ACK":
			key += " " + body.Phase
		case op == "CALL":
			key += " " + body.Intent.Opcode
		}
	}
	st := p.ops[key]
	if st == nil {
		st = &t5OpStat{}
		p.ops[key] = st
	}
	st.n++
	st.took += took
	st.max = max(st.max, took)
	st.saves += p.saves - p.attributed
	p.attributed = p.saves
}

// opLines reports the ops by total host time, with the recall phases (the
// VIEW_ACKs) also per recall.
func (p *t5Probe) opLines(recalls int) []string {
	keys := make([]string, 0, len(p.ops))
	for k := range p.ops {
		keys = append(keys, k)
	}
	sort.Slice(keys, func(a, b int) bool { return p.ops[keys[a]].took > p.ops[keys[b]].took })
	lines := []string{"T5 ops (rig host time from issue to reply, NOT a lab time): op, count, total s, mean ms, max ms, saves, saves per op"}
	for _, k := range keys {
		st := p.ops[k]
		lines = append(lines, fmt.Sprintf("T5 op %-28s %6d %8.2f %8.1f %8.1f %6d %5.2f", k, st.n, st.took.Seconds(), ms(st.took)/float64(st.n), ms(st.max), st.saves, float64(st.saves)/float64(st.n)))
	}
	var ack time.Duration
	acks := 0
	for k, st := range p.ops {
		if strings.HasPrefix(k, "VIEW_ACK ") {
			ack += st.took
			acks += st.n
		}
	}
	if recalls > 0 {
		lines = append(lines, fmt.Sprintf("T5 recall phases: %d VIEW_ACKs over %d recalls, %.1f ms host time per ACK, %.1f ms per recall", acks, recalls, ms(ack)/float64(max(acks, 1)), ms(ack)/float64(recalls)))
	}
	return lines
}

func (p *t5Probe) failpoint(point string) error {
	if point != "state-protected" || !p.counting {
		return nil
	}
	size, cuts := 0, 0
	_ = p.db.View(func(tx *bolt.Tx) error {
		b := tx.Bucket([]byte(version))
		size = len(b.Get([]byte("state")))
		return b.Bucket(cutBucket).ForEach(func(_, v []byte) error { cuts += len(v); return nil })
	})
	p.counted += size + cuts
	p.maxCounted = max(p.maxCounted, size+cuts)
	p.saves++
	if p.saves%16 == 1 && p.encode != nil {
		begin := time.Now()
		n, err := p.encode()
		p.sample += time.Since(begin)
		if err == nil {
			p.sampled++
			p.sampleBytes += n
		}
	}
	p.bytes += size
	p.maxBytes = max(p.maxBytes, size)
	if p.minBytes == 0 || size < p.minBytes {
		p.minBytes = size
	}
	return nil
}

// setupSize is t5Scale.setup with the ftruncate size as a parameter.
func (s *t5Scale) setupSize(size int) {
	root := s.call(0, "ROOT", map[string]any{}).Capabilities[0]
	flags := map[string]any{"access": "READWRITE", "append": false, "create": true, "exclusive": true, "sync": "ORDINARY", "truncate": false}
	created := s.call(0, "CREATE", map[string]any{"parent": root, "name": hex.EncodeToString([]byte("full")), "mode": 0600, "umask": 0, "flags": flags})
	s.object, s.description = created.Capabilities[0], created.Capabilities[1]
	times := map[string]any{"atime": nil, "mtime": nil, "ctime": nil, "atime_now": false, "mtime_now": false}
	s.call(0, "TRUNCATE", map[string]any{"object": s.object, "description": s.description, "size": size, "times": times})
}

func envInt(t *testing.T, name string, fallback int) int {
	t.Helper()
	v := os.Getenv(name)
	if v == "" {
		return fallback
	}
	n, err := strconv.Atoi(v)
	if err != nil {
		t.Fatalf("%s: %v", name, err)
	}
	return n
}

func ms(d time.Duration) float64 { return float64(d) / float64(time.Millisecond) }

// processCPU is this process's user plus system CPU time.
func processCPU() time.Duration {
	var u syscall.Rusage
	if syscall.Getrusage(syscall.RUSAGE_SELF, &u) != nil {
		return 0
	}
	return time.Duration(u.Utime.Nano() + u.Stime.Nano())
}

// processWchar is /proc/self/io's wchar, or 0 where there is none.
func processWchar() int64 {
	raw, err := os.ReadFile("/proc/self/io")
	if err != nil {
		return 0
	}
	for _, line := range bytes.Split(raw, []byte("\n")) {
		if v, ok := strings.CutPrefix(string(line), "wchar: "); ok {
			n, _ := strconv.ParseInt(v, 10, 64)
			return n
		}
	}
	return 0
}
