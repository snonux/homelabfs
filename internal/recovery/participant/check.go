package participant

import (
	"crypto/sha256"
	"fmt"
	"slices"
	"strconv"
	"strings"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/recovery/transition"
)

// CheckDir verifies all files of one directory of the answers (Directory) or of the asks (AskDirectory), as a load does. dir
// is relative to the control root. It is for a reader that has to know that nothing in it is hidden by damage and that
// no record is missing. A temporary file passes: nothing relied on it.
func CheckDir(dir string, files map[string][]byte) error {
	parts := strings.Split(dir, "/")
	if len(parts) != 3 || parts[0] != Directory && parts[0] != AskDirectory {
		return corrupt("files outside of the directory of an attempt")
	}
	cluster, err := fsapi.ParseUUID(parts[1])
	if err != nil {
		return err
	}
	attempt, err := fsapi.ParseUUID(parts[2])
	if err != nil {
		return err
	}
	if parts[0] == AskDirectory {
		return checkAsks(cluster, attempt, files)
	}
	return checkAnswers(cluster, attempt, files)
}

func checkAnswers(cluster, attempt record.UUID, files map[string][]byte) error {
	for name, raw := range files {
		base, unfinished := strings.CutSuffix(name, tmpSuffix)
		var step uint16
		if _, err := fmt.Sscanf(base, "s%05d", &step); err != nil || base != fileName(step) {
			return corrupt("unexpected entry " + name)
		}
		if unfinished {
			continue
		}
		a, err := DecodeAnswer(raw)
		if err == nil && (a.Cluster != cluster || a.Key != transition.Key{Attempt: attempt, Code: step, Instance: a.Key.Instance}) {
			err = corrupt("foreign answer")
		}
		if err != nil {
			return fmt.Errorf("%s: %w", name, err)
		}
	}
	return nil
}

func checkAsks(cluster, attempt record.UUID, files map[string][]byte) error {
	var ordinals []uint64
	for name := range files {
		base, unfinished := strings.CutSuffix(name, tmpSuffix)
		n, err := askOrdinal(base)
		if err != nil {
			return corrupt("unexpected entry " + name)
		}
		if !unfinished {
			ordinals = append(ordinals, n)
		}
	}
	slices.Sort(ordinals)
	a := newAskAttempt()
	for i, n := range ordinals {
		if n != uint64(i)+1 {
			return corrupt("no " + askName(uint64(i)+1))
		}
		if err := a.take(files[askName(n)], cluster, attempt, n); err != nil {
			return fmt.Errorf("%s: %w", askName(n), err)
		}
	}
	return nil
}

// DecodeAsk gives one record of the asks to a reader that walks its fields for what it names.
func DecodeAsk(raw []byte) (any, error) { return decodeAsk(raw) }

func askOrdinal(name string) (uint64, error) {
	n, err := strconv.ParseUint(strings.TrimSuffix(strings.TrimPrefix(name, "a"), askSuffix), 10, 64)
	if err == nil && name != askName(n) {
		err = corrupt("no name of a record")
	}
	return n, err
}

// take makes raw the next record, if it is one of this place.
func (a *askAttempt) take(raw []byte, cluster, attempt record.UUID, n uint64) error {
	r, err := decodeAsk(raw)
	if err != nil {
		return err
	}
	if r.Cluster != cluster || r.Attempt != attempt || r.Ordinal != n || r.Previous != a.last() {
		return corrupt("a record of another place")
	}
	if err := a.allows(r); err != nil {
		return corrupt(err.Error())
	}
	a.apply(r, sha256.Sum256(raw))
	return nil
}
