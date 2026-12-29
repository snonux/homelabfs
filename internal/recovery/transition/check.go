package transition

import (
	"fmt"
	"slices"
	"strings"

	"git.buetow.org/homelabfs/internal/fsapi"
)

// Directory is the log's directory in the control root of the controller's node.
const Directory = "transition-v1"

// CheckDir verifies all files of one log, as a load does. dir is relative to the control root. It is for a reader that has
// to know that nothing in it is hidden by damage and that no record is missing. A temporary file passes: nothing
// relied on it.
func CheckDir(dir string, files map[string][]byte) error {
	parts := strings.Split(dir, "/")
	if len(parts) != 4 || parts[0] != Directory || parts[2] != "attempts" && parts[2] != "volumes" {
		return fmt.Errorf("%w: files outside of a log", ErrCorrupt)
	}
	cluster, err := fsapi.ParseUUID(parts[1])
	if err != nil {
		return err
	}
	if _, err := fsapi.ParseUUID(parts[3]); err != nil {
		return err
	}
	var ordinals []uint64
	for name := range files {
		base, temp := strings.CutSuffix(name, tempSuffix)
		n, ok := parseName(base)
		if !ok {
			return fmt.Errorf("%w: file %q", ErrCorrupt, name)
		}
		if !temp {
			ordinals = append(ordinals, n)
		}
	}
	slices.Sort(ordinals)
	s, prev := &Store{cluster: cluster}, []byte(nil)
	for i, n := range ordinals {
		raw := files[recordName(n)]
		if n != uint64(i)+1 {
			return fmt.Errorf("%w: hole before %s", ErrCorrupt, recordName(n))
		}
		r, err := Decode(raw)
		if err == nil {
			err = s.checkLink(r, n, prev, parts[2] == "attempts")
		}
		if err != nil {
			return fmt.Errorf("%s: %w", recordName(n), err)
		}
		prev = raw
	}
	return nil
}
