package cluster

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/vfs"
)

// The marks of disk-fill in a control directory (docs/design/Fill-an-older-disk.md). FillBegunName is there from before the first write until
// everything is there: such a disk is neither the older one nor a whole one. FillDoneName says what the last one that ended brought.
const (
	FillBegunName = "disk-fill-begun-v1"
	FillDoneName  = "disk-fill-v1"
)

// ErrFilling refuses a directory in which a disk-fill did not end.
var ErrFilling = errors.New("a disk-fill began here and did not end")

func checkNotFilling(dir string) error {
	name := filepath.Join(dir, FillBegunName)
	if _, err := os.Lstat(name); errors.Is(err, fs.ErrNotExist) {
		return nil
	} else if err != nil {
		return err
	}
	return fmt.Errorf("%w: %s is there, so this disk may lack frames that this node wrote. Give the same disk-fill again; never remove the mark", ErrFilling, name)
}

// CheckPicture reads node.json in dir, which may be a picture of a directory, and wants it to be of node. It takes no lock.
func CheckPicture(dir string, node fsapi.UUID) (retErr error) {
	name := filepath.Join(dir, "node.json")
	f, err := openPrivate(name)
	if err != nil {
		return nodeError(name, err)
	}
	defer func() { retErr = errors.Join(retErr, f.Close()) }()
	raw, err := io.ReadAll(io.LimitReader(f, 4097))
	if err != nil {
		return err
	}
	return identifies(raw, name, node)
}

// LaunchFile gives the name and the bytes of the record of a start, as the start itself makes them.
func LaunchFile(l Identity) (name string, raw []byte, err error) {
	raw, err = json.Marshal(incarnationManifest{FormatVersion: 1, Cluster: l.Cluster.String(), Node: l.Node.String(), Incarnation: l.Incarnation.String()})
	return incarnationsDir + "/" + l.Incarnation.String() + ".json", append(raw, '\n'), err
}

// BindNewDisk does to a new control directory what the first start of node does, without a start: it names the cluster and makes the directory of
// the starts. So starts from before can be recorded there (AddLaunch). Again it changes nothing. The caller holds the directory (HoldStopped).
func BindNewDisk(ctx context.Context, disk *vfs.OS, cluster, node fsapi.UUID) error {
	if err := bindCluster(ctx, disk, cluster, node); err != nil {
		return err
	}
	if err := disk.Mkdir(ctx, incarnationsDir, 0o700); err != nil && !errors.Is(err, fs.ErrExist) {
		return err
	}
	return disk.SyncDir(ctx, ".")
}

// AddLaunch records a start of the node that its disk does not know, for disk-fill. The caller holds the directory (HoldStopped).
func AddLaunch(ctx context.Context, disk vfs.FS, l Identity) error {
	name, raw, err := LaunchFile(l)
	if err != nil {
		return err
	}
	return vfs.PublishFile(ctx, disk, name+".tmp", name, raw, nil)
}

// OrdersLaunches says whether the starts in disk are a chain, to which none can be added in the middle.
func OrdersLaunches(ctx context.Context, disk vfs.Discovery) (bool, error) {
	_, err := disk.Stat(ctx, orderDir)
	if errors.Is(err, fs.ErrNotExist) {
		return false, nil
	}
	return err == nil, err
}

// Later are the starts that the chain of a disk lacks, oldest first.
type Later struct {
	Starts []Identity
	before Identity // the last one in the chain of the disk, if there is one
	number int      // the place of the first one in the chain
}

// LaterLaunches compares two directories of the node self that keep their starts as a chain, for disk-fill. The chain of disk has to be the beginning
// of that of last, which has to be whole. self needs no incarnation.
func LaterLaunches(ctx context.Context, disk, last *vfs.OS, self Identity) (l Later, err error) {
	whole, ids, err := launchChain(ctx, last, self)
	if err != nil {
		return l, err
	}
	if len(ids) != len(whole) {
		without := maps.Clone(ids)
		for _, one := range whole {
			delete(without, one.Incarnation)
		}
		if len(without) != 1 || len(ids) != len(whole)+1 {
			return l, fmt.Errorf("it has %d starts, and its chain %d", len(ids), len(whole))
		}
		for id := range without { // the last one was cut off before it got its place
			whole = append(whole, Identity{Cluster: self.Cluster, Node: self.Node, Incarnation: id})
		}
	}
	mine, ids, err := launchChain(ctx, disk, self)
	if err != nil {
		return l, err
	}
	if len(mine) > len(whole) || !slices.Equal(mine, whole[:len(mine)]) {
		return l, errors.New("the chain of starts there is not a longer one than this disk has: the two went different ways")
	}
	l = Later{Starts: whole[len(mine):], number: len(mine) + 1}
	for _, one := range mine {
		delete(ids, one.Incarnation)
	}
	if len(l.Starts) > 0 {
		delete(ids, l.Starts[0].Incarnation) // of a fill that was stopped between its two records
	}
	if len(ids) > 0 {
		return l, errors.New("this disk has a start that is not in its chain")
	}
	if len(mine) > 0 {
		l.before = mine[len(mine)-1]
	}
	return l, nil
}

// ChainAndOthers compares them too, for starts of which not each has a place in the chain. With all_origin_takeover that is the rule: only the first
// start is an ordered one. One chain has to be the beginning of the other. l are the starts that the chain of last has and that of disk lacks; others
// are those of last without a place. Nobody knows the order of these.
func ChainAndOthers(ctx context.Context, disk, last *vfs.OS, self Identity) (l Later, others map[fsapi.UUID]bool, err error) {
	whole, others, err := launchChain(ctx, last, self)
	if err != nil {
		return l, nil, err
	}
	mine, ids, err := launchChain(ctx, disk, self)
	if err != nil {
		return l, nil, err
	}
	if n := min(len(mine), len(whole)); !slices.Equal(mine[:n], whole[:n]) {
		return l, nil, errors.New("the two chains of starts went different ways")
	}
	for _, one := range whole {
		delete(others, one.Incarnation)
	}
	if len(whole) <= len(mine) {
		return l, others, nil
	}
	l = Later{Starts: whole[len(mine):], number: len(mine) + 1}
	for _, one := range mine {
		delete(ids, one.Incarnation)
	}
	delete(ids, l.Starts[0].Incarnation) // of a fill that was stopped between its two records
	if len(ids) > 0 {
		return Later{}, nil, errors.New("the chain of starts goes on there, and this disk has a start that is not in it")
	}
	if len(mine) > 0 {
		l.before = mine[len(mine)-1]
	}
	return l, others, nil
}

// launchChain reads the chain of starts, and the starts that have a record. What a stopped fill did not publish does not count.
func launchChain(ctx context.Context, disk *vfs.OS, self Identity) (chain []Identity, ids map[fsapi.UUID]bool, err error) {
	published := func(dir string) ([]vfs.Entry, error) {
		all, err := listBounded(ctx, disk, dir, 4097)
		return slices.DeleteFunc(all, func(e vfs.Entry) bool { return strings.HasSuffix(e.Name, ".tmp") }), err
	}
	all, err := published(incarnationsDir)
	if err != nil {
		return nil, nil, err
	}
	ids = map[fsapi.UUID]bool{}
	for _, e := range all {
		id, err := fsapi.ParseUUID(strings.TrimSuffix(e.Name, ".json"))
		if err != nil {
			return nil, nil, err
		}
		ids[id] = true
	}
	entries, err := published(orderDir)
	if err != nil {
		return nil, nil, err
	}
	chain, err = verifyOrder(ctx, disk, self, entries)
	return chain, ids, err
}

// AddLaterLaunches puts these starts at the end of the chain of disk. The caller holds the directory, in which a mark says that a fill is under
// way: between the two records of a start none would go on here. step runs behind each one.
func AddLaterLaunches(ctx context.Context, disk *vfs.OS, l Later, step func(string) error) error {
	before := l.before
	for i, one := range l.Starts {
		if err := AddLaunch(ctx, disk, one); err != nil {
			return err
		}
		if err := step("launch"); err != nil {
			return err
		}
		entry, err := orderedEntry(ctx, disk, one, before, l.number+i)
		if err != nil {
			return err
		}
		raw, err := json.Marshal(entry)
		if err != nil {
			return err
		}
		name := orderDir + "/" + orderName(l.number+i, one.Incarnation)
		if err := vfs.PublishFile(ctx, disk, name+".tmp", name, append(raw, '\n'), nil); err != nil {
			return err
		}
		if err := step("order"); err != nil {
			return err
		}
		before = one
	}
	return nil
}

// FilledAttempts are the takeovers that the marks of disk-fill in the control directory dir name, by the hash in hex of the authority that they
// were against. Another node answered them, and this one may have done so on a disk that is gone.
func FilledAttempts(dir string) (map[string][]fsapi.UUID, error) {
	out := map[string][]fsapi.UUID{}
	marks, err := filled(dir)
	for _, m := range marks {
		for _, text := range m.Attempts {
			id, err := fsapi.ParseUUID(text)
			if err != nil {
				return nil, fmt.Errorf("%s: attempt %q: %w", m.name, text, err)
			}
			if !slices.Contains(out[m.Authority], id) {
				out[m.Authority] = append(out[m.Authority], id)
			}
		}
	}
	return out, err
}

// FilledUnserved are the authorities, by their hash in hex, of which disk-fill proved that they never served, and under which this node is the partner
// on a new disk. So the disk lacks no frame that anybody was told of, though it has none of the launch that the authority names.
func FilledUnserved(dir string) (map[string]bool, error) {
	out := map[string]bool{}
	marks, err := filled(dir)
	for _, m := range marks {
		if m.Unserved {
			out[m.Authority] = true
		}
	}
	return out, err
}

// FilledJournal is a journal under one authority. A launch has the same ID of its journal under each.
type FilledJournal struct {
	Authority [32]byte
	Journal   fsapi.UUID
}

// FilledLost are the launches whose own disk is gone, as disk-fill made a new one in its place. Each journal of them in brought has frames here: what
// another disk had of it. Nothing is here of any other one, as a fill brings none of an authority before.
func FilledLost(dir string) (launches map[fsapi.UUID]bool, brought map[FilledJournal]bool, err error) {
	launches, brought = map[fsapi.UUID]bool{}, map[FilledJournal]bool{}
	marks, err := filled(dir)
	if err != nil {
		return nil, nil, err
	}
	for _, m := range marks {
		if !m.NewDisk {
			continue
		}
		for _, text := range slices.Concat(m.Launches, m.Silent, m.Lost) { // Launches are only those that it still lacked
			id, err := fsapi.ParseUUID(text)
			if err != nil {
				return nil, nil, fmt.Errorf("%s: launch %q: %w", m.name, text, err)
			}
			launches[id] = true
		}
		for _, j := range m.Journals {
			id, err := fsapi.ParseUUID(j.Journal)
			if err != nil {
				return nil, nil, fmt.Errorf("%s: journal %q: %w", m.name, j.Journal, err)
			}
			if j.Ends == 0 {
				continue
			}
			b := FilledJournal{Journal: id}
			if n, err := hex.Decode(b.Authority[:], []byte(m.Authority[:min(len(m.Authority), 64)])); err != nil || n != len(b.Authority) || len(m.Authority) != 64 {
				return nil, nil, fmt.Errorf("%s: authority %q", m.name, m.Authority)
			}
			brought[b] = true
		}
	}
	return launches, brought, nil
}

type filledMark struct {
	name      string
	Authority string   `json:"authority"`
	Attempts  []string `json:"attempts"`
	Unserved  bool     `json:"never_served"`
	NewDisk   bool     `json:"new_disk"`
	Launches  []string `json:"launches"`
	Silent    []string `json:"launches_without_a_frame"`
	Lost      []string `json:"launches_of_the_lost_disk"`
	Journals  []struct {
		Journal string `json:"journal"`
		Ends    uint64 `json:"ends"`
	} `json:"journals"`
}

func filled(dir string) (out []filledMark, err error) {
	for _, name := range []string{FillBegunName, FillDoneName} {
		raw, err := os.ReadFile(filepath.Join(dir, name))
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}
		m := filledMark{name: name}
		if err == nil {
			err = json.Unmarshal(raw, &m)
		}
		if err != nil {
			return nil, fmt.Errorf("%s: %w", name, err)
		}
		out = append(out, m)
	}
	return out, nil
}
