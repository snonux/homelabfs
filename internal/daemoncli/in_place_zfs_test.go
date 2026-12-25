package daemoncli

import (
	"bufio"
	"bytes"
	crand "crypto/rand"
	"encoding/json"
	"fmt"
	"io"
	"math/rand/v2"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/fsapi"
)

const (
	pastFiles = 16
	pastSize  = 200 << 10 // the largest size
	pastFirst = 64 << 10  // the first one
	// pastTime is for the history on a slow disk. After it something else takes the space, so
	// that the end comes soon.
	pastTime = 100 * time.Second
	// pastLate is when the history ends even so. Near the end of a quota each write may wait for ZFS.
	pastLate = 150 * time.Second
)

// history is a random history of writes, truncates and setattrs in a few files that are there,
// and what they must hold. The same seed and the same answers give the same commands, so the
// parent of a daemon that was killed knows what it acknowledged from one byte for each answer.
type history struct {
	largest int
	r       *rand.Rand
	files   [pastFiles][]byte
	modes   [pastFiles]uint16
	maybe   pastStep // was sent and not answered: done or not
	unsure  bool
}

type pastStep struct {
	file  int
	op    fsapi.Operation
	at    int
	data  []byte
	size  int
	mode  uint16
	grows bool
}

func newHistory(largest int) *history {
	h := &history{largest: largest, r: rand.New(rand.NewPCG(uint64(largest), 5))}
	for i := range h.files {
		h.files[i] = h.random(pastFirst)
		h.modes[i] = 0o600
	}
	return h
}

func (h *history) random(n int) []byte {
	b := make([]byte, n)
	for i := range b {
		b[i] = byte(h.r.Uint32())
	}
	return b
}

// step draws the next command. Most write one byte, and with a larger history some more.
func (h *history) step() pastStep {
	s := pastStep{file: h.r.IntN(pastFiles)}
	have := len(h.files[s.file])
	switch k := h.r.IntN(100); {
	case k < 4:
		s.op, s.size = fsapi.Truncate, h.r.IntN(pastSize)
		s.grows = s.size > have
	case k < 8:
		s.op, s.mode = fsapi.Setattr, 0o600|uint16(h.r.IntN(64))
	default:
		n := 1
		if h.largest > 1 && k < 60 {
			n = 1 + h.r.IntN(min(h.largest, 8<<10))
		}
		if h.largest > 1 && k == 99 {
			n = h.largest
		}
		s.op, s.at = fsapi.Write, h.r.IntN(max(1, have))
		s.at = min(s.at, pastSize-n)
		s.data, s.grows = h.random(n), s.at+n > have
	}
	return s
}

// done puts an acknowledged step into what the files hold.
func (h *history) done(s pastStep) {
	f := h.files[s.file]
	resize := func(n int) {
		f = append(f, make([]byte, max(0, n-len(f)))...)[:n]
	}
	switch s.op {
	case fsapi.Truncate:
		resize(s.size)
	case fsapi.Setattr:
		h.modes[s.file] = s.mode
	default:
		resize(max(len(f), s.at+len(s.data)))
		copy(f[s.at:], s.data)
	}
	h.files[s.file] = f
}

func pastName(i int) string { return fmt.Sprintf("in-place-%02d", i) }

// pastDriver sends a history to a volume.
type pastDriver struct {
	*history
	v       *smallVolume
	l       *localService
	made    []fsapi.Result
	answers io.Writer // a byte for each: '+' done, '-' no space; the one that ends it 'D' done, 'F' no space
}

func (d *pastDriver) prepare() {
	d.v.t.Helper()
	for i, data := range d.files {
		made := send(d.v.t, d.l, fsapi.Command{Operation: fsapi.Create, Parent: d.l.service.FrontendInfo().Root, Name: pastName(i), Mode: 0o600, Flags: fsapi.OpenFlags{Access: fsapi.ReadWrite, Create: true, Exclusive: true}})
		d.made = append(d.made, made)
		send(d.v.t, d.l, fsapi.Command{Operation: fsapi.Write, Handle: made.Handle, Data: data})
	}
}

// next sends one step and tells whether it was refused.
func (d *pastDriver) next() (s pastStep, refused bool) {
	d.v.t.Helper()
	s = d.step()
	c := fsapi.Command{Operation: s.op, Object: d.made[s.file].Attr.Object, Size: int64(s.size)}
	switch s.op {
	case fsapi.Write:
		c = fsapi.Command{Operation: s.op, Handle: d.made[s.file].Handle, Offset: int64(s.at), Data: s.data}
	case fsapi.Setattr:
		c = fsapi.Command{Operation: s.op, Object: c.Object, Attributes: fsapi.Attributes{Mode: &s.mode}}
	}
	switch code := d.v.ask(d.l, c).Code; code {
	case fsapi.OK:
		d.done(s)
		return s, false
	case fsapi.NoSpace:
		return s, true
	default:
		d.v.t.Fatalf("operation %d on the full dataset: %v", s.op, code)
		return s, true
	}
}

// run goes on until a command in place is refused as well, which comes after the first one that
// grows, and with forever until it is killed.
func (d *pastDriver) run(forever bool) {
	d.v.t.Helper()
	begin, others, growth, full := time.Now(), false, 0, false
	for n := 1; !full || forever; n++ {
		if !others && !full && time.Since(begin) > pastTime {
			others = true
			d.takeSpace(n)
		}
		s, refused := d.next()
		answer := byte('+')
		if refused {
			answer = '-'
		}
		if refused && s.grows && growth == 0 {
			growth = n
		}
		late := time.Since(begin) > pastLate
		if (refused && !s.grows || late) && !full {
			full, answer = true, map[bool]byte{true: 'F', false: 'D'}[refused]
			d.enough(n, growth, time.Since(begin), late)
		}
		if d.answers != nil {
			if _, err := d.answers.Write([]byte{answer}); err != nil {
				d.v.t.Fatal(err)
			}
		}
	}
}

// enough requires that the disk was the reason of the refusal.
func (d *pastDriver) enough(n, growth int, took time.Duration, late bool) {
	d.v.t.Helper()
	reserve, _ := d.l.service.DiskReserve()
	free := d.v.free()
	if late {
		d.v.t.Log("the time is over: the last number below is of the last command, and none in place was refused")
	}
	d.v.t.Logf("after %v: the first command that grows was refused at %d and the first in place at %d; %d bytes are free, the reserve is %d", took.Round(time.Second), growth, n, free, reserve)
	if free > reserve+1<<20 {
		d.v.t.Fatal("the disk has room, so another limit of the volume was met first: take a smaller quota")
	}
}

// takeSpace leaves less than the reserve, so that commands that grow are refused, and half
// of the part for those in place.
func (d *pastDriver) takeSpace(n int) {
	d.v.t.Helper()
	reserve, _ := d.l.service.DiskReserve()
	leave, free := reserve-512<<10, d.v.free()
	d.v.t.Logf("%d commands in %v, and %d bytes are free over the reserve: something else takes them now", n, pastTime, int64(free)-int64(reserve))
	if free <= leave {
		return
	}
	d.v.writeOthers(free - leave)
}

// writeOthers writes a file of that many bytes beside the volume.
func (v *smallVolume) writeOthers(n uint64) {
	v.t.Helper()
	b := make([]byte, n)
	_, _ = crand.Read(b)
	if err := os.WriteFile(v.others(), b, 0o600); err != nil {
		v.t.Fatal(err)
	}
}

func (v *smallVolume) others() string { return filepath.Join(filepath.Dir(v.c.VolumeDir), "others") }

// live runs the history until the dataset is full and then stops the volume, or kills it.
func (v *smallVolume) live() bool {
	v.t.Helper()
	v.past, v.made = newHistory(v.history), pastFiles
	if v.kill {
		v.liveAndDie()
		return true
	}
	d := &pastDriver{history: v.past, v: v, l: v.open()}
	d.prepare()
	d.run(false)
	if err := d.l.close(); err != nil {
		v.failed("the stop on the full dataset", err)
		return false
	}
	return true
}

const pastEnv = "HOMELABFS_TEST_HISTORY"

type pastOrder struct {
	Config  Config
	History int
}

// liveAndDie runs the history in a process of its own and kills that a moment after the
// dataset was full, while it goes on.
func (v *smallVolume) liveAndDie() {
	v.t.Helper()
	raw, err := json.Marshal(pastOrder{v.c, v.history})
	if err != nil {
		v.t.Fatal(err)
	}
	program, err := os.Executable()
	if err != nil {
		v.t.Fatal(err)
	}
	r, w, err := os.Pipe()
	if err != nil {
		v.t.Fatal(err)
	}
	defer func() { _ = r.Close() }()
	child := exec.CommandContext(v.t.Context(), program, "-test.run=^TestHistoryChild$", "-test.v")
	child.Env = append(os.Environ(), pastEnv+"="+string(raw))
	child.ExtraFiles = []*os.File{w}
	var said bytes.Buffer
	child.Stdout, child.Stderr = &said, &said
	err = child.Start()
	_ = w.Close()
	if err != nil {
		v.t.Fatal(err)
	}
	answers := v.follow(bufio.NewReader(r), func() {
		time.Sleep(time.Duration(rand.IntN(300)) * time.Millisecond)
		_ = child.Process.Kill()
	})
	err = child.Wait()
	v.t.Logf("the daemon was killed (%v) after %d answers; it said:\n%s", err, answers, said.Bytes()[max(0, said.Len()-1500):])
}

// follow plays the answers of the child, and calls full at the first refusal in place.
func (v *smallVolume) follow(r *bufio.Reader, full func()) (n int) {
	v.t.Helper()
	killed := false
	for ; ; n++ {
		s := v.past.step()
		answer, err := r.ReadByte()
		if err != nil {
			v.past.maybe, v.past.unsure = s, true
			break
		}
		if answer == '+' || answer == 'D' {
			v.past.done(s)
		}
		if answer == 'F' || answer == 'D' {
			killed = true
			go full()
		}
	}
	if !killed {
		v.t.Error("the daemon ended before the dataset was full")
	}
	return n
}

func TestHistoryChild(t *testing.T) {
	raw := os.Getenv(pastEnv)
	if raw == "" {
		t.Skip("child: run only by the cases that kill")
	}
	var o pastOrder
	if err := json.Unmarshal([]byte(raw), &o); err != nil {
		t.Fatal(err)
	}
	v := &smallVolume{t: t, c: o.Config}
	d := &pastDriver{history: newHistory(o.History), v: v, l: v.open(), answers: os.NewFile(3, "answers")}
	d.prepare()
	d.run(true)
}

// check reads all back. Of the step that was not answered either all or nothing may be there.
func (h *history) check(v *smallVolume, l *localService) {
	v.t.Helper()
	var other *history
	if h.unsure {
		c := *h
		for i := range c.files {
			c.files[i] = bytes.Clone(c.files[i])
		}
		c.done(h.maybe)
		other = &c
	}
	for i := range h.files {
		data, mode := v.readFile(l, pastName(i))
		if !h.holds(i, data, mode) && (other == nil || !other.holds(i, data, mode)) {
			v.t.Fatalf("%s: %d bytes, mode %o; %d bytes, mode %o were acknowledged", pastName(i), len(data), mode, len(h.files[i]), h.modes[i])
		}
	}
	v.t.Logf("the volume opened, and all %d files are as the history acknowledged them", len(h.files))
}

func (h *history) holds(i int, data []byte, mode uint16) bool {
	return bytes.Equal(data, h.files[i]) && mode == h.modes[i]
}

// readFile reads without a reference and a pin, which need space.
func (v *smallVolume) readFile(l *localService, name string) (data []byte, mode uint16) {
	v.t.Helper()
	at := send(v.t, l, fsapi.Command{Operation: fsapi.Lookup, Parent: l.service.FrontendInfo().Root, Name: name, Unreferenced: true})
	h := send(v.t, l, fsapi.Command{Operation: fsapi.Open, Object: at.Attr.Object, Flags: fsapi.OpenFlags{Access: fsapi.ReadOnly}}).Handle
	for int64(len(data)) < at.Attr.Size {
		got := send(v.t, l, fsapi.Command{Operation: fsapi.Read, Handle: h, Offset: int64(len(data)), Size: smallWrite}).Data
		if len(got) == 0 {
			v.t.Fatalf("%s ends at %d of %d", name, len(data), at.Attr.Size)
		}
		data = append(data, got...)
	}
	send(v.t, l, fsapi.Command{Operation: fsapi.Release, Handle: h})
	return data, uint16(at.Attr.Mode & 0o7777)
}
