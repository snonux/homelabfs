// Package zfsmodel is a small model of the zfs program for tests of the hold
// tool: datasets, snapshots with properties, and holds, in the output format of
// "zfs -H". It knows only the calls that zfshold makes; any other one fails.
package zfsmodel

import (
	"context"
	"fmt"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"

	"git.buetow.org/homelabfs/internal/snapshot/zfshold"
)

// Dataset is a file system.
type Dataset struct {
	GUID, EncryptionRoot string
	Properties           map[string]string // user properties, which its snapshots inherit
	Dir                  string            // where it is mounted, "" if it is not
	Snapshots            string            // where its snapshots are to be seen
	Below                []string          // mount points below Dir
}

type snap struct {
	guid, txg uint64
	written   string
	local     map[string]string
	holds     []string
}

// Pool is the model. Set its fields before the first call.
type Pool struct {
	Datasets map[string]*Dataset
	// Taken is called inside "zfs snapshot", for the content.
	Taken func(dataset, snapshot string) error
	// Before may fail a call before it has an effect, After one that had it.
	Before, After func(args []string) error

	mu    sync.Mutex
	snaps map[string]*snap
	txg   uint64
	Calls [][]string
}

// MountOf says which dataset is mounted at dir.
func (p *Pool) MountOf(dir string) (zfshold.Mount, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	for name, d := range p.Datasets {
		if d.Snapshots != "" && filepath.Dir(dir) == d.Snapshots && p.snaps[name+"@"+filepath.Base(dir)] != nil {
			return zfshold.Mount{Dataset: name + "@" + filepath.Base(dir), Root: dir}, nil
		}
		if d.Dir == dir {
			return zfshold.Mount{Dataset: name, Root: dir, Snapshots: d.Snapshots, Below: d.Below}, nil
		}
	}
	return zfshold.Mount{Dataset: "zroot/ROOT/default", Root: "/"}, nil // an unmounted dataset leaves the one below
}

// Run is the zfs program.
func (p *Pool) Run(ctx context.Context, args ...string) ([]byte, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if p.Before != nil {
		if err := p.Before(args); err != nil {
			return nil, err
		}
	}
	p.mu.Lock()
	p.Calls = append(p.Calls, slices.Clone(args))
	out, err := p.run(args)
	p.mu.Unlock()
	if err == nil && p.After != nil {
		err = p.After(args)
	}
	if err != nil {
		return nil, err
	}
	return []byte(out), nil
}

func (p *Pool) run(args []string) (string, error) {
	name := args[len(args)-1]
	switch strings.Join(args[:len(args)-1], " ") {
	case "list -H -o name -t filesystem,volume -r":
		return p.below(name)
	case "list -H -o name -t snapshot -d 1":
		return p.snapshots(name)
	case "holds -H":
		s, err := p.snapshot(name)
		if err != nil {
			return "", err
		}
		var out strings.Builder
		for _, tag := range s.holds {
			fmt.Fprintf(&out, "%s\t%s\tSun Dec 27 12:00 2026\n", name, tag)
		}
		return out.String(), nil
	}
	switch {
	case args[0] == "get" && strings.Join(args[1:4], " ") == "-Hp -o property,value,source" && len(args) == 6:
		return p.get(strings.Split(args[4], ","), name)
	case args[0] == "snapshot":
		return "", p.take(args[1:len(args)-1], name)
	case args[0] == "hold" && len(args) == 3:
		return "", p.hold(args[1], name)
	}
	return "", fmt.Errorf("the model does not know: zfs %q", args)
}

func (p *Pool) below(name string) (string, error) {
	if p.Datasets[name] == nil {
		return "", fmt.Errorf("cannot open '%s': dataset does not exist", name)
	}
	out := []string{name}
	for d := range p.Datasets {
		if strings.HasPrefix(d, name+"/") {
			out = append(out, d)
		}
	}
	slices.Sort(out)
	return strings.Join(out, "\n") + "\n", nil
}

func (p *Pool) snapshots(name string) (string, error) {
	if p.Datasets[name] == nil {
		return "", fmt.Errorf("cannot open '%s': dataset does not exist", name)
	}
	var out strings.Builder
	for s := range p.snaps {
		if strings.HasPrefix(s, name+"@") {
			fmt.Fprintln(&out, s)
		}
	}
	return out.String(), nil
}

func (p *Pool) snapshot(name string) (*snap, error) {
	if s := p.snaps[name]; s != nil {
		return s, nil
	}
	return nil, fmt.Errorf("cannot open '%s': dataset does not exist", name)
}

func (p *Pool) take(options []string, name string) error {
	dataset, _, _ := strings.Cut(name, "@")
	switch {
	case p.Datasets[dataset] == nil:
		return fmt.Errorf("cannot open '%s': dataset does not exist", dataset)
	case p.snaps[name] != nil:
		return fmt.Errorf("cannot create snapshot '%s': dataset already exists", name)
	}
	p.txg++
	s := &snap{guid: 9000 + p.txg, txg: p.txg, written: "4096", local: map[string]string{}}
	for i := 0; i+1 < len(options); i += 2 {
		k, v, _ := strings.Cut(options[i+1], "=")
		s.local[k] = v
	}
	if p.Taken != nil {
		if err := p.Taken(dataset, name); err != nil {
			return err
		}
	}
	if p.snaps == nil {
		p.snaps = map[string]*snap{}
	}
	p.snaps[name] = s
	return nil
}

func (p *Pool) hold(tag, name string) error {
	s, err := p.snapshot(name)
	if err != nil {
		return err
	}
	if slices.Contains(s.holds, tag) {
		return fmt.Errorf("cannot hold snapshot '%s': tag already exists on this dataset", name)
	}
	s.holds = append(s.holds, tag)
	return nil
}

func (p *Pool) get(properties []string, name string) (string, error) {
	dataset, _, isSnapshot := strings.Cut(name, "@")
	d := p.Datasets[dataset]
	if d == nil {
		return "", fmt.Errorf("cannot open '%s': dataset does not exist", name)
	}
	native, local := map[string]string{"type": "filesystem", "guid": d.GUID, "encryptionroot": d.EncryptionRoot}, d.Properties
	if isSnapshot {
		s, err := p.snapshot(name)
		if err != nil {
			return "", err
		}
		native = map[string]string{"type": "snapshot", "guid": strconv.FormatUint(s.guid, 10), "createtxg": strconv.FormatUint(s.txg, 10), "referenced": "4096", "written": s.written}
		local = s.local
	}
	var out strings.Builder
	for _, k := range properties {
		v, source := "-", "-"
		if x, ok := native[k]; ok {
			v = x
		} else if x, ok := local[k]; ok {
			v, source = x, "local"
		} else if x, ok := d.Properties[k]; ok {
			v, source = x, "inherited from "+dataset
		}
		fmt.Fprintf(&out, "%s\t%s\t%s\n", k, v, source)
	}
	return out.String(), nil
}

// Add puts a snapshot there that somebody else took.
func (p *Pool) Add(name string, properties map[string]string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.snaps == nil {
		p.snaps = map[string]*snap{}
	}
	p.txg++
	p.snaps[name] = &snap{guid: 9000 + p.txg, txg: p.txg, written: "4096", local: properties}
}

// SetWritten changes a snapshot's "written", as the destruction of the one
// before it does.
func (p *Pool) SetWritten(name, bytes string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.snaps[name].written = bytes
}

// Forget destroys a snapshot.
func (p *Pool) Forget(name string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	delete(p.snaps, name)
}

// Changes counts the calls that change the pool.
func (p *Pool) Changes() (n int) {
	p.mu.Lock()
	defer p.mu.Unlock()
	for _, c := range p.Calls {
		if c[0] == "snapshot" || c[0] == "hold" {
			n++
		}
	}
	return n
}
