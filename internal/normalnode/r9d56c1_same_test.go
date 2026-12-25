package normalnode

import (
	"bytes"
	"crypto/sha256"
	"errors"
	"fmt"
	"strings"
	"testing"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/replication/memory"
	"git.buetow.org/homelabfs/internal/transport"
)

// Independent review of task 9d5, slice 6c1. See REVIEW-9d5-6c.md. This file uses
// nothing of the slice, so that it also runs on the commit before it: the two
// transcripts must be equal.

// r9Sent are the envelopes from x to y so far.
func (c *clientWorld) r9Sent(x, y int) (out []transport.Frame) {
	c.net.settle()
	c.net.mu.Lock()
	defer c.net.mu.Unlock()
	for _, f := range c.net.sent {
		if f.Source == c.nodes[x].launch.Node && f.Destination == c.nodes[y].launch.Node {
			out = append(out, f)
		}
	}
	return out
}

func r9Class(err error) string {
	if err == nil {
		return "ok"
	}
	for _, known := range []error{memory.ErrState, memory.ErrConflict, memory.ErrInvalid, memory.ErrOrder, fsapi.Stale, fsapi.Invalid, fsapi.Permission} {
		if errors.Is(err, known) {
			return known.Error()
		}
	}
	return err.Error()
}

// r9Transcript hands A every message that C ever sent once more and says what A sent
// back: its kind, and whether A had sent exactly that before.
func (c *clientWorld) r9Transcript(order string) string {
	var cl *closure
	c.machine(func(a *closure) { cl = a })
	header := c.net.b.header(roleC, roleA)
	said := map[string]bool{}
	payload := func(f transport.Frame) (string, string) {
		if m, err := record.DecodeControl(f.Body); err == nil {
			return fmt.Sprintf("%T", m.Payload), fmt.Sprintf("%#v", m.Payload)
		}
		r, err := record.DecodeNormal(f.Body)
		if err != nil {
			return "other", string(f.Body)
		}
		return fmt.Sprintf("%T", r.Payload), string(f.Body)
	}
	for _, f := range c.r9Sent(roleA, roleC) {
		_, text := payload(f)
		said[text] = true
	}
	var messages []transport.Frame
	for _, f := range c.r9Sent(roleC, roleA) {
		same := false
		for _, m := range messages {
			same = same || bytes.Equal(m.Body, f.Body)
		}
		if !same {
			messages = append(messages, f)
		}
	}
	if order == "backwards" {
		for i, j := 0, len(messages)-1; i < j; i, j = i+1, j-1 {
			messages[i], messages[j] = messages[j], messages[i]
		}
	}
	var out strings.Builder
	for _, f := range messages {
		before := len(c.r9Sent(roleA, roleC))
		var what string
		var err error
		if m, bad := record.DecodeControl(f.Body); bad == nil {
			switch p := m.Payload.(type) {
			case record.Durable:
				if order == "changed" {
					p.Through += 3
				}
				what, err = fmt.Sprintf("DURABLE of kind %d", p.Last.Kind), cl.durable(c.t.Context(), header, p)
			case record.Cancel:
				what, err = "CANCEL", cl.cancel(c.t.Context(), header, p)
			default:
				continue
			}
		} else {
			ref, bad := record.NormalReference(f.Body)
			if bad != nil {
				continue
			}
			what, err = fmt.Sprintf("DATA of kind %d", ref.Kind), cl.data(c.t.Context(), header, ref, f.Body)
		}
		fmt.Fprintf(&out, "%s: %s;", what, r9Class(err))
		for _, a := range c.r9Sent(roleA, roleC)[before:] {
			kind, text := payload(a)
			fmt.Fprintf(&out, " %s same=%v", kind, said[text])
		}
		out.WriteString("\n")
	}
	return out.String()
}

// C loses its session at its k-th envelope of a create, for each k, comes back and ends
// the slot. Then A gets everything again: in order, backwards, and with a DURABLE that
// claims more. Run it on both commits and compare the lines.
func TestR9d56c1SameAnswersAsBefore(t *testing.T) {
	for k := int64(0); k <= 14; k++ {
		c := newHolderWorld(t, 62000+uint64(k))
		c.writes(roleC, "one")
		if k > 0 {
			at, session := c.lost(c.ac, k), c.ac
			r, err := c.create(roleC, "two")
			if err != nil {
				t.Fatal(err)
			}
			// The k-th envelope is lost, or the call ends without one: settle alone
			// can return before the envelope is sent.
			ended := make(chan struct{})
			go func() {
				defer close(ended)
				_, _ = r.Completion().Wait(t.Context())
			}()
			select {
			case <-at:
			case <-ended:
			}
			c.net.settle()
			select {
			case <-at:
				c.away(roleC, session)
				_ = c.code(r)
				c.net.settle()
				c.net.lose.set(nil)
				c.net.open(roleA, roleC)
			default:
				_ = c.code(r)
				c.net.lose.set(nil)
			}
			c.until("the slot ends", c.quiescent)
		}
		c.writes(roleB, "three")
		slots := strings.Join(c.slots(), ",")
		for _, order := range []string{"in order", "backwards", "changed"} {
			text := c.r9Transcript(order)
			sum := sha256.Sum256([]byte(text))
			t.Logf("k=%d %q %s: %d messages, transcript %x", k, slots, order, strings.Count(text, "\n"), sum[:4])
			// CANCEL of a slot that has ended since gets UNKNOWN, by design.
			if strings.Contains(strings.ReplaceAll(text, "record.CancelReply same=false", ""), "same=false") {
				t.Errorf("another answer than the first:\n%s", text)
			}
		}
		if now := strings.Join(c.slots(), ","); now != slots {
			t.Errorf("k=%d: %q, then %q", k, slots, now)
		}
	}
}
