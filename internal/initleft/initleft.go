// Package initleft decides whether a directory holds only what an interrupted
// init leaves, so that a refusal may advise to remove it. It changes nothing.
package initleft

import (
	"encoding/binary"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/journal/segment"
)

const (
	firstSegment = "00000000000000000001-open.hfj"
	// maxGenesis is far above the size of a genesis: one OPEN, one VOLUME_INIT.
	maxGenesis = 64 << 10
)

// Doubt says why dir may hold data, or returns "" when it provably holds
// nothing but what init makes: the directories dirs and the regular file
// file or its temporary name, each or none of them. An entry that is
// something else, or cannot be read, is a doubt.
func Doubt(dir, file string, dirs ...string) string {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return err.Error()
	}
	for _, e := range entries {
		made := e.IsDir() && slices.Contains(dirs, e.Name()) ||
			e.Type().IsRegular() && (e.Name() == file || e.Name() == file+".tmp")
		if !made {
			return fmt.Sprintf("%s is not what init makes", filepath.Join(dir, e.Name()))
		}
	}
	return ""
}

// VolumeDoubt is Doubt for a volume in dir whose journal is in source. Every
// start makes a workspace, so each of unused must be empty; but a copy can lack
// the workspaces, and all acknowledged data is in source, so that may hold no
// more than the genesis.
func VolumeDoubt(dir, file, source string, unused []string) string {
	if doubt := Doubt(dir, file, "source", "reservations", "workspaces"); doubt != "" {
		return doubt
	}
	for _, name := range unused {
		entries, err := os.ReadDir(name)
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if err != nil {
			return err.Error()
		}
		if len(entries) != 0 {
			return fmt.Sprintf("the volume was opened before (%s is not empty)", name)
		}
	}
	whole, doubt := genesis(source)
	if doubt != "" || whole {
		return doubt
	}
	// Init writes the file last. With it, or with a source kept elsewhere, a
	// missing genesis is a journal that is not there now, as when its disk is not
	// mounted.
	if filepath.Dir(source) != dir {
		return fmt.Sprintf("%s has no journal", source)
	}
	for _, name := range []string{file, file + ".tmp"} {
		if _, err := os.Lstat(filepath.Join(dir, name)); !errors.Is(err, fs.ErrNotExist) {
			return fmt.Sprintf("%s has no journal, although init writes %s after it", source, name)
		}
	}
	return ""
}

// genesis walks the one path that a genesis makes: a single directory in
// each level of segments/<volume>/<generation>/<configuration>/<epoch>/owner,
// then the first segment. An interrupted init can stop at any level;
// whole says that it got to the end of the genesis.
func genesis(source string) (whole bool, doubt string) {
	var parts []string
	for {
		dir := filepath.Join(append([]string{source}, parts...)...)
		entries, err := os.ReadDir(dir)
		if errors.Is(err, fs.ErrNotExist) && len(parts) == 0 {
			return false, ""
		}
		if err != nil {
			return false, err.Error()
		}
		if len(entries) == 0 {
			return false, ""
		}
		e := entries[0]
		name := filepath.Join(dir, e.Name())
		if len(entries) > 1 {
			return false, fmt.Sprintf("%s holds more than a genesis", dir)
		}
		if len(parts) == 6 && e.Type().IsRegular() && e.Name() == firstSegment {
			return genesisDoubt(name, strings.Join(parts, "/"))
		}
		if !e.IsDir() || !level(len(parts), e.Name()) {
			return false, fmt.Sprintf("%s is not of a genesis", name)
		}
		parts = append(parts, e.Name())
	}
}

// level tells whether name can be the directory at depth of a stream's path.
func level(depth int, name string) bool {
	switch depth {
	case 0:
		return name == "segments"
	case 1, 2, 3:
		_, err := fsapi.ParseUUID(name)
		return err == nil
	case 4:
		return name == fmt.Sprintf("e%020d", 1)
	case 5:
		return name == "owner"
	}
	return false
}

// genesisDoubt accepts a segment only if it is whole frames of this stream: an
// OPEN and at most a VOLUME_INIT after it. A torn frame can be the beginning of
// anything, so it is a doubt.
func genesisDoubt(name, stream string) (whole bool, doubt string) {
	info, err := os.Lstat(name)
	if err != nil {
		return false, err.Error()
	}
	if info.Size() > maxGenesis {
		return false, fmt.Sprintf("%s holds more than a genesis", name)
	}
	raw, err := os.ReadFile(name)
	if err != nil {
		return false, err.Error()
	}
	for n := 0; n == 0 || len(raw) > 0; n++ {
		size := len(raw)
		if size >= record.HeaderSize {
			size = int(min(int64(size), int64(binary.BigEndian.Uint32(raw[20:]))))
		}
		r, err := record.Decode(raw[:size])
		if err != nil {
			return false, fmt.Sprintf("%s has a record that cannot be read: %v", name, err)
		}
		_, open := r.Payload.(record.SegmentOpen)
		_, volume := r.Payload.(record.VolumeInit)
		h := r.Header
		of := segment.Stream{Volume: h.Volume, Generation: h.Generation, Configuration: h.Configuration, Epoch: h.Epoch, Kind: 1}
		expected := n == 0 && open || n == 1 && volume
		if of.Directory() != stream || !expected {
			return false, fmt.Sprintf("%s holds more than a genesis", name)
		}
		raw, whole = raw[size:], volume
	}
	return whole, ""
}

// Keep is the advice whenever there is a doubt.
const Keep = "data may be there: do not remove or change anything; if this is a volume or node, restore the file from a snapshot"
