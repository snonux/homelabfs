package normalnode

import (
	"bytes"
	"fmt"
	"runtime"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/replication/origin"
)

// Task 9d5, slice 6c7: what C's origin keeps of the operations of C's clients.

// ofC is C's origin and the IDs of all that C ever requested.
func (c *clientWorld) ofC() (o *origin.Origin, ids []fsapi.UUID) {
	c.t.Helper()
	o, err := c.nodes[roleC].r.Origin()
	if err != nil {
		c.t.Fatal(err)
	}
	for _, f := range c.r9Sent(roleC, roleA) {
		if m, err := record.DecodeControl(f.Body); err == nil {
			if q, ok := m.Payload.(record.Request); ok {
				ids = append(ids, q.Operation)
			}
		}
	}
	return o, ids
}

// answersAgain sends C every PUBLISHED and every frame that A ever sent it once more.
func (c *clientWorld) answersAgain() (sent int) {
	c.t.Helper()
	for _, f := range c.r9Sent(roleA, roleC) {
		m, err := record.DecodeControl(f.Body)
		if p, ok := m.Payload.(record.Published); err == nil && ok {
			err = c.net.send(roleA, roleC, p)
		} else if err == nil {
			continue
		} else {
			err = c.net.carriers[roleA].Data(c.t.Context(), c.nodes[roleC].launch, f.Body)
		}
		if err != nil {
			c.t.Fatal(err)
		}
		sent++
	}
	c.net.settle()
	return sent
}

// With the key C's origin knows no operation any more once its call has the answer, and all
// that A says about them again is dropped without ending the session. Without the key it knows
// all of them; what they take is in the log.
func TestClientForgetsItsOperations(t *testing.T) {
	const writes, size = 40, 1000
	for _, key := range []bool{true, false} {
		c := newClientWorldLimited(t, 10700, ClientOptions{ReadTimeout: time.Second, HolderWait: testHolderWait, Retirement: key}, ledgerLimits(100))
		file := c.file(roleC, "file")
		write := func(n int) {
			t.Helper()
			if r := c.done(roleC, fsapi.Command{Operation: fsapi.Write, Object: file, Data: bytes.Repeat([]byte{byte(n)}, size)}); r.Code != fsapi.OK {
				t.Fatalf("write %d: %v", n, r.Code)
			}
		}
		for n := range writes {
			write(n)
		}
		o, ids := c.ofC()
		known := 0
		for _, id := range ids {
			if _, ok := o.Status(id); ok {
				known++
			}
		}
		if len(ids) != writes+1 || key && known != 0 || !key && known != len(ids) {
			t.Fatalf("key %v: C's origin knows %d of %d operations", key, known, len(ids))
		}
		from := len(c.r9Sent(roleC, roleA))
		again := c.answersAgain()
		if now := len(c.r9Sent(roleC, roleA)); again < 5*writes || now != from || !c.nodes[roleC].r.SessionReady(c.ac) {
			t.Fatalf("key %v: after %d late messages C sent %d more, the session is ready: %v; %v", key, again, now-from, c.nodes[roleC].r.SessionReady(c.ac), c.net.carriers[roleC].LastError())
		}
		write(writes)
		if !key {
			heap := func() uint64 {
				runtime.GC()
				runtime.GC()
				var m runtime.MemStats
				runtime.ReadMemStats(&m)
				return m.HeapAlloc
			}
			before := heap()
			o.ForgetAnswered()
			t.Logf("without the key C's origin holds %d bytes for each write of %d", (int64(before)-int64(heap()))/int64(len(ids)+1), size)
		}
	}
}

// C's session is lost at each message of a write in turn. While the write is in doubt C's origin
// knows it, whatever the client heard. Once it is over, the next mutation takes it along, unless
// A never granted it: then the ID stays.
func TestClientForgetsNothingInDoubt(t *testing.T) {
	doubt, withdrawn := 0, 0
	for k := int64(1); k <= messages(t, 10710); k++ {
		c := newLedgerWorld(t, 10710+uint64(k), 100)
		at := c.lost(c.ac, k)
		r, err := c.create(roleC, "file")
		if err != nil {
			t.Fatal(err)
		}
		<-at
		c.away(roleC, c.ac)
		code := c.code(r)
		o, ids := c.ofC()
		if code == fsapi.IO {
			doubt++
			if st, known := o.Status(ids[0]); !known || st.State == origin.Replied {
				t.Fatalf("cut %d: in doubt, and the origin has %v, %+v", k, known, st)
			}
		}
		c.net.lose.set(nil)
		c.net.open(roleA, roleC)
		c.ends(fmt.Sprintf("cut %d", k), code)
		o, ids = c.ofC()
		for _, id := range ids {
			if st, known := o.Status(id); known && !st.Withdrawn {
				t.Fatalf("cut %d: the origin still has %+v", k, st)
			} else if known {
				withdrawn++
			}
		}
	}
	if doubt < 5 || withdrawn == 0 {
		t.Fatalf("%d cuts left a write in doubt, %d were withdrawn", doubt, withdrawn)
	}
}
