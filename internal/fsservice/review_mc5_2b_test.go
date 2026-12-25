package fsservice

import (
	"bytes"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/fsapi"
)

// The attacks of the second look at mc5, slice 2: the store tells its end under its own lock.

// failing starts a volume whose next commit fails, with logf.
func failing(t *testing.T, logf func(string, ...any)) (*fixture, uint64) {
	t.Helper()
	l := flooredVolume(t, true, func(*Config) {})
	f := l.f.killed(true)
	data := f.breakable()
	f.c.Logf = logf
	f.start()
	h, code := openFile(f, "kept")
	if code != fsapi.OK {
		t.Fatal(code)
	}
	var fault error = syscall.EIO
	data.fail.Store(&fault)
	return f, uint64(h)
}

func (f *fixture) writes(h uint64, i int) fsapi.Errno {
	return f.try(fsapi.Command{Operation: fsapi.Write, Handle: fsapi.OpenHandle(h), Data: bytes.Repeat([]byte{byte(i)}, largeWrite)}).Code
}

// TestReviewStopBesideReaders: everybody who asks the service or its store while the store tells
// its end gets an answer, and the service still closes. What was acknowledged is there afterwards.
func TestReviewStopBesideReaders(t *testing.T) {
	for range 5 {
		f, h := failing(t, func(string, ...any) {})
		stop := make(chan struct{})
		var asking sync.WaitGroup
		for _, ask := range []func(){
			func() { _ = f.service.Status() },
			func() { _ = f.service.PassStatus() },
			func() { _ = f.service.Trim(); _, _ = f.service.FinalRefusal() },
			func() { _, _ = f.service.applied.Store.Totals(t.Context()) },
			func() { _, _ = f.service.applied.Store.Stat(t.Context(), f.c.Storage.Root) },
			func() { f.service.copyHistoryForTest() },
		} {
			asking.Go(func() {
				for {
					select {
					case <-stop:
						return
					default:
						ask()
					}
				}
			})
		}
		done := make(chan int64)
		go func() {
			last := int64(-1)
			for i := range 200 {
				if f.writes(h, i) != fsapi.OK {
					break
				}
				last = int64(i)
			}
			close(stop)
			asking.Wait()
			_ = f.service.Close()
			done <- last
		}()
		select {
		case last := <-done:
			if cause, final := f.service.FinalRefusal(); !final || cause != fsapi.IO {
				t.Errorf("refusal %v, final %t", cause, final)
			}
			if last < 0 {
				t.Fatal("fixture: no write")
			}
			f.reopens(last)
		case <-time.After(60 * time.Second):
			t.Fatal("somebody waits for ever")
		}
	}
}

func (s *Service) copyHistoryForTest() {
	if s.history != nil {
		s.copyHistory(nil)
	}
}

// TestReviewStopWithASlowLog: the reader of the log hangs just when the store tells its end. The
// log line is written under the store's lock, so what still gets an answer?
func TestReviewStopWithASlowLog(t *testing.T) {
	hang, hanging := make(chan struct{}), make(chan struct{})
	var once sync.Once
	f, h := failing(t, func(format string, _ ...any) {
		if strings.Contains(format, "the store stopped") {
			once.Do(func() { close(hanging) })
			<-hang
		}
	})
	defer close(hang)
	answers := make(chan fsapi.Errno, 200)
	go func() {
		for i := range 200 {
			code := f.writes(h, i)
			answers <- code
			if code != fsapi.OK {
				return
			}
		}
	}()
	select {
	case <-hanging:
	case <-time.After(30 * time.Second):
		t.Fatal("fixture: the store never stopped")
	}
	if _, final := f.service.FinalRefusal(); !final {
		t.Error("the front end cannot answer IO")
	}
	for {
		select {
		case code := <-answers:
			if code == fsapi.OK {
				continue
			}
			t.Log("the command under way:", code)
		case <-time.After(time.Minute): // the reader hangs until the test ends, so a command that waits for it never comes
			t.Error("a command waits for the reader of the log")
		}
		return
	}
}
