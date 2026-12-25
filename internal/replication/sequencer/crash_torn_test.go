package sequencer_test

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/journal/segment"
	"git.buetow.org/homelabfs/internal/recovery/tornwitness"
	"git.buetow.org/homelabfs/internal/vfs"
)

// How a journal opens again after a power cut in the middle of an append: by the rule of
// the daemon (docs/spec/Checkpoints-W3-daemon-retention.md, "A torn earlier journal").
// The start does not open it. The operator's journal-repair-tail sets the cut end aside,
// if no file on any node's disk names the frame or a later one. Every other damage stays
// refused, also a last frame of full length with wrong bytes.

var (
	// errNamed: somebody was told of the cut frame.
	errNamed = errors.New("the cut frame is named")
	// errZeros is the open gap of the product (docs/design/Core-client-release.md, "Still
	// open", W2): the disk made the length of the last file durable before its bytes, so it
	// ends in zeros. Nothing sets that aside, and the whole frames before it are refused too.
	errZeros = errors.New("the last file ends in zeros")
)

// zeroTail reports whether the last file of s ends in a zero, as no whole frame here does.
func (n *crashNode) zeroTail(s record.OriginStream) bool {
	ctx, last := context.Background(), ""
	d, err := n.disk.OpenDir(ctx, segment.OriginDirectory(s))
	if err != nil {
		return false
	}
	for err == nil {
		var entries []vfs.Entry
		entries, err = d.ReadDir(ctx, 256)
		for _, e := range entries {
			if strings.HasPrefix(e.Name, "s") {
				last = max(last, e.Name)
			}
		}
	}
	if d.Close() != nil || !errors.Is(err, io.EOF) || last == "" {
		return false
	}
	f, err := n.disk.Open(ctx, segment.OriginDirectory(s)+"/"+last, os.O_RDONLY, 0)
	if err != nil {
		return false
	}
	info, err := f.(crashFile).Stat(ctx)
	if err != nil || info.Size == 0 {
		return false
	}
	b := []byte{1}
	_, err = f.ReadAt(ctx, b, info.Size-1)
	return (err == nil || errors.Is(err, io.EOF)) && f.Close() == nil && b[0] == 0
}

// setAside does for the journal s what journal-repair-tail does with the witnesses of all
// other nodes. The error is that of the open if s has no cut end.
func (n *crashNode) setAside(s record.OriginStream, refused error) error {
	ctx := context.Background()
	limits := segment.OriginLimits{Instance: crashLimits}
	end, err := segment.FindOwnCutEnd(ctx, n.disk, s, limits)
	if err != nil {
		if n.zeroTail(s) {
			err = fmt.Errorf("%w: %w", errZeros, err)
		}
		return err
	}
	if end == nil {
		return refused
	}
	q := tornwitness.Question{Stream: s, Sequence: end.Sequence, End: tornwitness.EndText(end.Length, end.SHA256), Starts: tornwitness.StartsText(nil)}
	for _, x := range n.w.nodes {
		own := end
		if x != n {
			own = nil
		}
		r, err := tornwitness.Scan(ctx, x.disk, q, own)
		if err != nil {
			return fmt.Errorf("the disk of node %d is no witness: %w", x.at, err)
		}
		if !r.Clear() {
			return fmt.Errorf("%w: node %d: %v", errNamed, x.at, r.Found)
		}
	}
	return segment.SetOwnCutEndAside(ctx, n.disk, limits, *end, segment.TornEvidenceDirectory(s)+"/note.json", []byte("{}\n"))
}
