package participant

import (
	"context"
	"encoding/binary"
	"errors"
	"hash/crc32"
	"os"
	"strings"
	"testing"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/vfs"
)

func refusalFits(detail string) error {
	h := record.ControlHeader{Authority: record.Hash{1}, Closure: id(1), Sender: launch(nodeC, life1), Receiver: launch(nodeB, life1), Session: id(4)}
	_, err := record.EncodeControl(record.NormalControl{Header: h, Payload: record.StepRefusal{Ask: id(5), Attempt: id(9), Step: StepGate,
		Verdict: record.StepPerson, Reason: record.StepPersonDamage, Detail: detail}})
	return err
}

// Finding 22. "Detail is the last error." The errors of this very package have line ends (errors.Join),
// and the codec refuses those. A node that puts its error in as it is cannot send the refusal, and is
// silent instead. Here: an attempt with two unreadable answers. Cured by record.StepDetail, which part 12 names
// as the only way from an error to the field; the codec stays strict.
func TestReviewT62ARealErrorBecomesADetail(t *testing.T) {
	disk, self := newDisk(t, 1, vfs.Lose), launch(nodeC, life1)
	d := start(t, disk, self)
	for _, step := range []uint16{StepGate, StepPromise} {
		handle(t, d, requestTo(t, step, self))
	}
	attempt := requestTo(t, StepGate, self).Key.Attempt
	for _, step := range []uint16{StepGate, StepPromise} {
		overwrite(t, disk, d.node.store.dir()+"/"+attempt.String()+"/"+fileName(step), []byte("damaged"))
	}
	d = start(t, disk, launch(nodeC, life2))
	_, err := d.node.Handle(t.Context(), requestTo(t, StepRights, launch(nodeC, life2)))
	if err == nil || !strings.Contains(err.Error(), "\n") {
		t.Fatalf("no error with a line end: %v", err)
	}
	if refusalFits(err.Error()) == nil {
		t.Fatal("the codec takes a line end")
	}
	detail := record.StepDetail(err)
	if err := refusalFits(detail); err != nil || strings.Count(detail, "s000") != 2 {
		t.Fatalf("%q: %v", detail, err)
	}
}

func overwrite(t *testing.T, disk *faultFS, name string, b []byte) {
	t.Helper()
	f, err := disk.Simulator.Open(context.Background(), name, os.O_RDWR|os.O_TRUNC, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.WriteAt(context.Background(), b, 0); err != nil {
		t.Fatal(err)
	}
	if err := errors.Join(f.Sync(context.Background()), f.Close()); err != nil {
		t.Fatal(err)
	}
}

// The new limit against what is stored: an answer that the build before could write, between the two
// limits. It is damage and not ErrNewer; only its attempt is blocked, every other answer and a new
// request go on, and no byte of it is changed. No daemon ever wrote one.
func TestReviewT62AnAnswerOverTheNewLimit(t *testing.T) {
	disk, self := newDisk(t, 1, vfs.Lose), launch(nodeC, life1)
	d := start(t, disk, self)
	small := handle(t, d, requestTo(t, StepGate, self))
	big := make([]byte, 1<<20)
	copy(big, answerMagic)
	binary.BigEndian.PutUint16(big[8:], 1)
	binary.BigEndian.PutUint32(big[16:], uint32(len(big)))
	binary.BigEndian.PutUint32(big[20:], uint32(len(big)-28))
	binary.BigEndian.PutUint32(big[len(big)-4:], crc32.Checksum(big[:len(big)-4], castagnoli))
	other := id(0x55)
	dir := d.node.store.dir() + "/" + other.String()
	if err := disk.Simulator.Mkdir(t.Context(), dir, 0o700); err != nil {
		t.Fatal(err)
	}
	f, err := disk.Simulator.Open(t.Context(), dir+"/"+fileName(StepRights), os.O_RDWR|os.O_CREATE, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.WriteAt(t.Context(), big, 0); err != nil {
		t.Fatal(err)
	}
	_ = f.Close()
	d = start(t, disk, launch(nodeC, life2))
	blocked := d.node.store.Blocked()
	if len(blocked) != 1 || !errors.Is(blocked[other], ErrCorrupt) || errors.Is(blocked[other], ErrNewer) {
		t.Fatalf("blocked %v", blocked)
	}
	resp, err := d.node.Handle(t.Context(), requestTo(t, StepGate, self))
	if err != nil {
		t.Fatal(err)
	}
	if a, err := DecodeAnswer(resp.Answer); err != nil || a.Request != small.Request {
		t.Fatalf("the small answer: %v", err)
	}
	if info, err := disk.Stat(t.Context(), dir+"/"+fileName(StepRights)); err != nil || info.Size != 1<<20 {
		t.Fatalf("%+v, %v", info, err)
	}
}

// The edge of the new limit, which the changed test T53 stays 37 below, as it stayed 36 below the old one: this size is taken, and one
// exclusion more is refused before anything is stopped or stored.
func TestReviewT62T53IsStillAtTheEdge(t *testing.T) {
	const most = 5840 // at 1 MiB it was 5886
	x, z := authority(0x20), authority(0x30)
	self := launch(nodeA, life1)
	for _, step := range []uint16{StepPromise, StepRights} {
		for n := most; n <= most+1; n++ {
			d, _ := startOver(t, newDisk(t, 1, vfs.Lose), self, &etcd{}, x, z)
			r := onePredecessor(t, step, self, x, 9, 3, 5, 4096)
			r.Closes = append(r.Closes, onePredecessor(t, step, self, z, 9, 3, 5, n-4096).Closes...)
			if string(r.Closes[0].Predecessor[:]) > string(r.Closes[1].Predecessor[:]) {
				r.Closes[0], r.Closes[1] = r.Closes[1], r.Closes[0]
			}
			before := d.open()
			_, err := d.ask(t.Context(), r)
			var no *Refusal
			switch {
			case n == most && err != nil:
				t.Errorf("step %d, %d: %v", step, n, err)
			case n > most && (!errors.As(err, &no) || no.Reason != ReasonSize || d.open() != before || before == 0):
				t.Errorf("step %d, %d: %v, %d of %d open", step, n, err, d.open(), before)
			}
		}
	}
}
