package normalnode

import (
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/transport"
)

// Review of 9d5 slice 6a, round 2: the word that a node looked for earlier data
// (EarlierDataChecked), and what the messages promise.

func isWord(f transport.Frame) bool {
	c, err := record.DecodeControl(f.Body)
	if err != nil {
		return false
	}
	_, ok := c.Payload.(record.EarlierDataChecked)
	return ok
}

// words returns every word sent so far, as sent.
func (n *memNet) words() (out []sentWire) {
	n.mu.Lock()
	defer n.mu.Unlock()
	for _, w := range n.wires {
		if isWord(w.frame) {
			out = append(out, w)
		}
	}
	return out
}

// forgetWord ends C's session and what A knows of C.
func (c *clientWorld) forgetWord() {
	a := c.nodes[roleA].r
	a.CloseSession(c.ac)
	c.nodes[roleC].r.CloseSession(c.ac)
	c.net.settle()
	a.mu.Lock()
	delete(a.confirmed, c.nodes[roleC].launch.Node)
	a.mu.Unlock()
}

func (c *clientWorld) waitsForC() bool {
	absent, silent := c.nodes[roleA].r.unconfirmed()
	return slices.Contains(append(absent, silent...), c.nodes[roleC].launch.Node)
}

// Both nodes tell A and nobody else, once for each session.
func TestR9d56a2OnlyATakesTheWord(t *testing.T) {
	c := newClientWorld(t, 6300, time.Second)
	c.net.settle()
	words := c.net.words()
	if len(words) != 2 {
		t.Fatalf("%d words", len(words))
	}
	for _, w := range words {
		if w.to != roleA || w.class != transport.Control {
			t.Fatalf("a word to node %d on class %v", w.to, w.class)
		}
	}
}

// A word of an earlier session counts neither before nor on the next session,
// even with the session's connection filled in.
func TestR9d56a2ReplayedWord(t *testing.T) {
	c := newClientWorld(t, 6301, time.Second)
	c.net.settle()
	var old sentWire
	for _, w := range c.net.words() {
		if w.frame.Session == c.ac {
			old = w
		}
	}
	c.forgetWord()
	a := c.net.carriers[roleA]
	if err := a.Deliver(old.class, old.wire); err == nil {
		t.Fatal("taken without a session")
	}
	r := c.nodes[roleC].r
	r.mu.Lock()
	r.checked = record.Hash{} // C has nothing to say now
	r.mu.Unlock()
	c.ac = c.net.open(roleA, roleC)
	c.net.settle()
	if err := a.Deliver(old.class, old.wire); err == nil {
		t.Fatal("taken on the next session")
	}
	if !c.waitsForC() {
		t.Fatal("the old word counts")
	}
}

// A lost word leaves A waiting, however long the session lives; the next session
// brings it again.
func TestR9d56a2LostWord(t *testing.T) {
	c := newClientWorld(t, 6302, time.Second)
	c.net.settle()
	c.forgetWord()
	c.net.lose.set(isWord)
	c.ac = c.net.open(roleA, roleC)
	c.net.settle()
	if r, err := c.create(roleC, "early"); err != nil || c.code(r) != fsapi.Unavailable || !c.waitsForC() || c.published() != 0 {
		t.Fatal("A granted without the word", err)
	}
	c.net.lose.set(nil)
	c.nodes[roleA].r.CloseSession(c.ac)
	c.nodes[roleC].r.CloseSession(c.ac)
	c.ac = c.net.open(roleA, roleC)
	c.net.settle()
	if r, err := c.create(roleC, "late"); err != nil || c.code(r) != fsapi.OK {
		t.Fatal(err, c.nodes[roleA].r.FirstWriteWait())
	}
}

// A word whose Send fails ends the session, so that it is sent again.
func TestR9d56a2WordNotSent(t *testing.T) {
	c := newClientWorld(t, 6303, time.Second)
	c.net.settle()
	c.forgetWord()
	c.net.refuse.set(func(f transport.Frame) error {
		if isWord(f) {
			return errors.New("broken connection")
		}
		return nil
	})
	c.net.ends = true // C may be that quick: once in the full suite of 2026-12-25
	c.ac = c.net.open(roleA, roleC)
	c.net.settle()
	if c.nodes[roleC].r.SessionReady(c.ac) || !c.waitsForC() {
		t.Fatal("C keeps a session on which A misses its word")
	}
}

// A word that overtakes the sender's READY counts only with it.
func TestR9d56a2WordBeforeReady(t *testing.T) {
	c := newClientWorld(t, 6304, time.Second)
	c.net.settle()
	c.forgetWord()
	c.net.holdReady = true
	c.ac = c.net.open(roleA, roleC)
	c.net.settle()
	if !c.waitsForC() {
		t.Fatal("the word counts before READY")
	}
	c.net.mu.Lock()
	readies := slices.Clone(c.net.readies)
	c.net.mu.Unlock()
	for _, deliver := range readies {
		if err := deliver(); err != nil {
			t.Fatal(err)
		}
	}
	c.net.settle()
	if len(readies) == 0 || c.waitsForC() {
		t.Fatal(len(readies), c.nodes[roleA].r.FirstWriteWait())
	}
}

// A check that passed for one authority is no word for the next one, on neither
// side.
func TestR9d56a2WordOfAnotherAuthority(t *testing.T) {
	c := newClientWorld(t, 6305, time.Second)
	c.net.settle()
	next := c.authority
	next.Volumes = slices.Clone(next.Volumes)
	next.Volumes[0].Epoch++
	a, member := c.nodes[roleA].r, c.nodes[roleC].r
	for _, r := range []*Replication{a, member} {
		if err := r.Install(next); err != nil {
			t.Fatal(err)
		}
	}
	if member.tellsChecked(c.nodes[roleA].launch) {
		t.Error("C still says that it looked")
	}
	if absent, silent := a.unconfirmed(); len(absent)+len(silent) != roles {
		t.Errorf("A keeps words of the old authority: %v %v", absent, silent)
	}
}

// Finding R2-2: the copy of an acknowledged write can be torn too, and so can a
// frame that was whole for long. The refusal says that a write cut that way was
// never acknowledged. This only shows it.
func TestR9d56a2TornCopyOfAnAcknowledgedWrite(t *testing.T) {
	c, _, ofC := written(t, 6307) // C's write is acknowledged
	fragment, data := frameOn(t, ofC, record.NormalFragmentKind)
	replica := "replica-v3" + strings.TrimPrefix(fragment, "origin-v3")
	err := CheckEarlierData(t.Context(), diskWith(t, map[string]string{replica: data[:100]}), c.authority)
	if !errors.Is(err, ErrEarlierData) {
		t.Fatal(err)
	}
	t.Log(err)
}
