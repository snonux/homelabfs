package tornwitness

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/vfs"
)

// The birth record (docs/spec/Checkpoints-W3-noted-disks.md, "The birth record"). The trace
// of a loss is a sign that is absent on a healthy disk, and a disk that was emptied, replaced
// or not mounted lacks it too. So a disk counts in a repair only with a sign that is there:
// the record that replication-serve made when the journal root was new, with one file for
// every start of the node since.

// The names of the birth record in a journal root.
const (
	BirthTree   = "birth-v1"
	BirthFile   = "born"
	BirthLaunch = "launch-"
	// BirthSince is the beginning of the name of the one empty file that says when the file born
	// last changed (its ctime in nanoseconds), as the file system said when the record was made.
	// No tool that copies files can give a file that time again (REVIEW-cl5-7.md, S3).
	BirthSince   = "since-"
	birthFormat  = "homelabfs.journal-birth/1"
	maxBirthSize = 1024
)

// Birth is what a whole birth record says.
type Birth struct {
	Cluster string `json:"cluster"`
	Node    string `json:"node"`
	// Launches are the incarnations of the starts that noted themselves here, sorted.
	Launches []string `json:"launches"`
	// Since is the change time that the record names for its file born, in nanoseconds.
	Since int64 `json:"since"`
}

type birthText struct {
	Format  string `json:"format"`
	Cluster string `json:"cluster"`
	Node    string `json:"node"`
	// File is the number of the file born itself on its file system. A copy that was made
	// file by file has another one.
	File  uint64 `json:"file"`
	Check string `json:"check"`
}

func (b birthText) sum() string {
	sum := sha256.Sum256(fmt.Appendf(nil, "%s\n%s\n%s\n%d\n", b.Format, b.Cluster, b.Node, b.File))
	return hex.EncodeToString(sum[:])
}

// EncodeBirth gives the bytes of the file born of node in cluster, which has the number file.
func EncodeBirth(cluster, node fsapi.UUID, file uint64) ([]byte, error) {
	b := birthText{Format: birthFormat, Cluster: cluster.String(), Node: node.String(), File: file}
	b.Check = b.sum()
	raw, err := json.Marshal(b)
	return append(raw, '\n'), err
}

// DecodeBirth reads the file born, which has the number file. An error says why the record
// is not whole or not of this file.
func DecodeBirth(raw []byte, file uint64) (Birth, error) {
	var b birthText
	dec := json.NewDecoder(strings.NewReader(string(raw)))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&b); err != nil || dec.More() {
		return Birth{}, errors.Join(errors.New("it does not decode"), err)
	}
	_, errC := fsapi.ParseUUID(b.Cluster)
	_, errN := fsapi.ParseUUID(b.Node)
	switch {
	case b.Format != birthFormat || b.Check != b.sum() || errC != nil || errN != nil:
		return Birth{}, fmt.Errorf("it is no whole record of format %s", birthFormat)
	case b.File != file:
		return Birth{}, fmt.Errorf("it was written as file number %d and is file number %d: this is a copy of a journal, not the journal", b.File, file)
	}
	return Birth{Cluster: b.Cluster, Node: b.Node, Launches: []string{}}, nil
}

// Unborn texts. NoBirth is for a journal root without the record.
const (
	NoBirth     = "its journal root has no birth record (" + BirthTree + "). A journal that was begun by a version before the record has none, and so has a directory that is not this node's journal: emptied, replaced, begun again, or its dataset not mounted"
	birthAdvice = "What to do: nothing to this journal, the cut end stays as it is, and this disk is in no repair. Never make or change " + BirthTree + " by hand, also not the owner or the mode of its files: only a start on a new, empty journal root of a node that never started makes one"
)

// birth reads BirthTree. Anything there that this version did not write makes the disk one
// that cannot be read; a record that is not whole, or is of another file, is said in Unborn.
func (s *scan) birth(ctx context.Context) error {
	entries, err := readEntries(ctx, s.root, BirthTree)
	if err != nil {
		return unread(BirthTree, err)
	}
	var born *vfs.Entry
	launches, since := []string{}, []int64{}
	for i, e := range entries {
		name := BirthTree + "/" + e.Name
		id, isLaunch := strings.CutPrefix(e.Name, BirthLaunch)
		_, idErr := fsapi.ParseUUID(id)
		switch {
		case !e.Info.Mode.IsRegular():
			return unread(name, errors.New("no regular file in the birth record"))
		case e.Name == BirthFile:
			born = &entries[i]
		case e.Name == BirthFile+".tmp": // a birth that a kill cut off; there is none
		case isLaunch && idErr == nil && e.Info.Size == 0:
			launches = append(launches, id)
		case sinceOf(e.Name) > 0 && e.Info.Size == 0:
			since = append(since, sinceOf(e.Name))
		default:
			return unread(name, errors.New("a file that this version does not write into the birth record"))
		}
		s.out.Files++
	}
	if born == nil {
		s.out.Unborn = "its birth record has no file " + BirthFile + ": the start that began it was cut off"
		return nil
	}
	raw, err := s.read(ctx, BirthTree+"/"+BirthFile, born.Info)
	if err != nil {
		return err
	}
	b, err := DecodeBirth(raw, born.Info.Identity.File)
	if err != nil || born.Info.Size > maxBirthSize {
		s.out.Unborn = fmt.Sprintf("its birth record %s/%s does not count: %v", BirthTree, BirthFile, err)
		return nil
	}
	if len(since) != 1 {
		s.out.Unborn = fmt.Sprintf("its birth record has %d files %sTIME and needs one: the start that began it was cut off, or a version before that file made it", len(since), BirthSince)
		return nil
	}
	slices.Sort(launches)
	b.Launches, b.Since = launches, since[0]
	s.out.Birth = &b
	return nil
}

// sinceOf reads the name of the file BirthSince, 0 if name is none.
func sinceOf(name string) int64 {
	text, ok := strings.CutPrefix(name, BirthSince)
	n, err := strconv.ParseInt(text, 10, 64)
	if !ok || err != nil || n <= 0 || strconv.FormatInt(n, 10) != text {
		return 0
	}
	return n
}

// FitBirth compares the record of r with the node whose disk it is: its cluster, its name,
// the incarnations of its control directory, and changed, the change time in nanoseconds that
// the file system gives for the file born now. What does not fit is said in r.Unborn.
func (r *Result) FitBirth(cluster, node fsapi.UUID, incarnations []string, changed int64) {
	if r.Birth == nil || r.Unborn != "" {
		return
	}
	have := slices.Clone(incarnations)
	slices.Sort(have)
	switch b := r.Birth; {
	case b.Cluster != cluster.String() || b.Node != node.String():
		r.Unborn = fmt.Sprintf("its birth record is of node %s in cluster %s, not of this node: the journal of another node lies here", b.Node, b.Cluster)
	case b.Since != changed:
		r.Unborn = fmt.Sprintf("its birth record says that its file %s last changed at %d, and the file system says %d: the file was made or changed since, so this is a copy of a journal (cp, rsync, tar, a restore from a backup), not the journal; or somebody changed the file, its owner, its mode or its links, or a backup put its read time back; or the power went in the first seconds after the record was made, and the file system wrote its log again (ZFS)", BirthFile, b.Since, changed)
	case !slices.Equal(have, b.Launches):
		r.Unborn = fmt.Sprintf("its birth record names %d starts of this node, and the node's control directory has %d (%s): the node started without this journal (another disk in its place, the dataset not mounted, the journal set back), or an older version ran on it, or a start was cut off before it could note itself", len(b.Launches), len(have), differ(have, b.Launches))
	}
}

// differ names the first incarnation that only one of the two sorted lists has.
func differ(control, record []string) string {
	for _, id := range control {
		if !slices.Contains(record, id) {
			return "the start " + id + " is not in the record"
		}
	}
	for _, id := range record {
		if !slices.Contains(control, id) {
			return "the record's start " + id + " is not in the control directory"
		}
	}
	return "the same start twice"
}
