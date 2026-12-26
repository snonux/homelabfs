package receiver

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"slices"
	"strings"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/journal/segment"
)

// RestartCopies lists the entire ordinary copy tree for a read-only
// LOCAL_VERIFY. Its caller must keep the tree immutable through the last
// scan. Unlike a running receiver, this pass cannot put aside a stray or
// repair a copy. The returned backend maps origin paths to copy paths.
func RestartCopies(ctx context.Context, b segment.Backend, a record.NormalAuthority, self record.UUID) ([]record.OriginStream, segment.Backend, error) {
	for _, root := range []string{quarantineRoot, gatedRoot, lostRoot} {
		if _, err := b.Stat(ctx, root); !errors.Is(err, fs.ErrNotExist) {
			if err == nil {
				err = fmt.Errorf("receiver: restart cannot verify %s", root)
			}
			return nil, nil, err
		}
	}
	if st, err := b.Stat(ctx, replicaRoot); errors.Is(err, fs.ErrNotExist) {
		return nil, segment.ReadOnly(replicaBackend{b}), ctx.Err()
	} else if err != nil {
		return nil, nil, err
	} else if st.Mode != fs.ModeDir|0700 || st.UID != uint32(os.Geteuid()) {
		return nil, nil, errors.New("receiver: expected a private copy tree")
	}
	tree := copyTree{disk: b, authority: a, self: self, left: 512}
	if err := tree.walk(ctx, nil); err != nil {
		return nil, nil, err
	}
	return tree.streams, segment.ReadOnly(replicaBackend{b}), ctx.Err()
}

type copyTree struct {
	disk      segment.Backend
	authority record.NormalAuthority
	self      record.UUID
	left      int
	streams   []record.OriginStream
}

func (t *copyTree) walk(ctx context.Context, parts []string) (retErr error) {
	if len(parts) == 7 {
		return t.add(parts)
	}
	name := strings.Join(append([]string{replicaRoot}, parts...), "/")
	d, err := t.disk.OpenDir(ctx, name)
	if err != nil {
		return err
	}
	defer func() { retErr = errors.Join(retErr, d.Close()) }()
	seen := map[string]bool{}
	for {
		entries, err := d.ReadDir(ctx, 32)
		if err != nil && !errors.Is(err, io.EOF) {
			return err
		}
		for _, e := range entries {
			if t.left == 0 {
				return segment.ErrLimit
			}
			t.left--
			if seen[e.Name] || e.Info.Mode != fs.ModeDir|0700 || e.Info.UID != uint32(os.Geteuid()) || !copyComponent(e.Name, len(parts)) {
				return fmt.Errorf("receiver: unexpected restart copy entry in %s", name)
			}
			seen[e.Name] = true
			if err := t.walk(ctx, append(parts, e.Name)); err != nil {
				return err
			}
		}
		if errors.Is(err, io.EOF) {
			return nil
		}
		if len(entries) == 0 {
			return io.ErrNoProgress
		}
	}
}

func copyComponent(text string, depth int) bool {
	if depth == 4 {
		var epoch uint64
		_, err := fmt.Sscanf(text, "e%d", &epoch)
		return err == nil && epoch > 0 && fmt.Sprintf("e%020d", epoch) == text
	}
	_, err := parseUUID(text)
	return err == nil
}

func (t *copyTree) add(parts []string) error {
	s, ok := streamAt(parts)
	a := t.authority
	if !ok || s.Origin == t.self || !slices.Contains(a.Admitted, s.Origin) || !slices.Contains(a.Admitted, t.self) ||
		!slices.ContainsFunc(a.Volumes, func(v record.NormalVolume) bool { return inVolume(a, v, s) && slices.Contains(v.Replicas, t.self) }) {
		return errors.New("receiver: copy outside restart authority")
	}
	if len(t.streams) >= 64 {
		return segment.ErrLimit
	}
	t.streams = append(t.streams, s)
	return nil
}
