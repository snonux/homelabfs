package segment

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"slices"
	"strings"
)

// NotedOwnName is the file in replica-lost-v3 that names every own journal of the disk's node
// which has the note of a loss. A noting writes it last, after every note is durable
// (receiver's noteAll; docs/spec/Checkpoints-W3-daemon-retention.md, "A disk that noted a loss
// proves, or is no witness"; REVIEW-cl5.md, M1). Without it, whole, nobody can tell an own
// journal that began after a loss from an older one whose note is missing. It is here because
// the receiver writes it and the scan of the repair reads it, and neither may import the other.
const NotedOwnName = "noted-own"

const notedOwnFormat = "homelabfs.journal-noted-own/1"

// MaxNotedOwn bounds the file: some 60000 journals.
const MaxNotedOwn = 16 << 20

type notedOwn struct {
	Format string   `json:"format"`
	Own    []string `json:"own"`
	Check  string   `json:"check"`
}

func notedOwnCheck(own []string) string {
	sum := sha256.Sum256([]byte(notedOwnFormat + "\n" + strings.Join(own, "\n") + "\n"))
	return hex.EncodeToString(sum[:])
}

// EncodeNotedOwn returns the file for these journals, each the directory of a stream below
// its tree, once and in order.
func EncodeNotedOwn(own []string) ([]byte, error) {
	names := slices.Compact(slices.Sorted(slices.Values(own)))
	if names == nil {
		names = []string{}
	}
	raw, err := json.MarshalIndent(notedOwn{notedOwnFormat, names, notedOwnCheck(names)}, "", " ")
	if err == nil && len(raw) >= MaxNotedOwn {
		err = fmt.Errorf("%d own journals with a note are more than the list takes", len(names))
	}
	return append(raw, '\n'), err
}

// DecodeNotedOwn reads a file of EncodeNotedOwn and nothing else. The names are not parsed.
func DecodeNotedOwn(raw []byte) ([]string, error) {
	var n notedOwn
	d := json.NewDecoder(bytes.NewReader(raw))
	d.DisallowUnknownFields()
	if err := d.Decode(&n); err != nil {
		return nil, err
	}
	if _, err := d.Token(); !errors.Is(err, io.EOF) {
		return nil, errors.New("something follows the list")
	}
	if n.Format != notedOwnFormat || n.Own == nil || n.Check != notedOwnCheck(n.Own) || !slices.IsSorted(n.Own) || len(slices.Compact(slices.Clone(n.Own))) != len(n.Own) {
		return nil, errors.New("not a whole list of format " + notedOwnFormat)
	}
	return n.Own, nil
}
