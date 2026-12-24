package powercut

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/index"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/storage"
)

// A start gives up its kept store when the redo has to merge into a block whose sum
// does not fit. A cut can do that without a fault: a command writes its block in
// place, unsynced, and its sum into the index, which is synced. Damage to the block
// reads the same. Only the block tells them apart, so it is compared with what the
// script ever put there.

// What stood in the block.
const (
	// BlockSince: what one command after the last checkpoint gave it.
	BlockSince = "a version since the checkpoint"
	// BlockMix: up to a sector border one version, behind it another. A
	// record border inside a block is a sector border too.
	BlockMix = "a mix"
	// BlockCheckpointed: what it held at the last checkpoint. That is what a cut
	// leaves if it took every later write of the block.
	BlockCheckpointed = "at the checkpoint"
	// BlockOlder: a version from before that. The checkpoint had synced a newer.
	BlockOlder = "older than the checkpoint"
	// BlockForeign: bytes that the script never put there.
	BlockForeign = "foreign"
)

const sector = 512

// BlockReport is the block that a refused start named. Commands are numbered as in the
// script, from 1.
type BlockReport struct {
	Sequence uint64 `json:"sequence"`
	Block    int64  `json:"block"`
	File     string `json:"file"`
	// Command is the one whose redo was refused, Checkpoint the last one that
	// the checkpoint holds.
	Command    int `json:"command"`
	Checkpoint int `json:"checkpoint"`
	// Rewritten is the first command that changed the block after the version found, of
	// a mix after the older one (0: none).
	Rewritten int `json:"rewritten"`
	// RewrittenAt is the frame of its COMMIT in the journal.
	RewrittenAt uint64 `json:"rewritten_at"`
	// Redone: the version found, of a mix the older one, is that of the one command which
	// the start before this one had redone when it was cut. It may be that redo's.
	Redone bool `json:"redone"`
	// Found is what stood there, Parts the commands that gave it (two for a mix,
	// which changes at byte Border).
	Found  string `json:"found"`
	Parts  []int  `json:"parts"`
	Border int    `json:"border"`
	SHA256 string `json:"sha256"`
	// Error is why it could not be decided.
	Error string `json:"error"`
}

// harmless reports that a cut leaves such a block without a fault: it holds only what
// commands after the checkpoint gave it, or it stands at the checkpoint and the journal
// holds a later command that rewrites it. In both cases that later write was not synced.
// Every command before synced was synced and none behind it (0: none is known); of that
// command itself nobody knows (syncedTo.against, which decides it by the journal). A
// missing number proves nothing. That the rebuilt state is right is judged apart.
func (b *BlockReport) harmless(synced int) bool {
	if b == nil || b.Error != "" || b.Checkpoint < 1 {
		return false
	}
	want := map[string]int{BlockCheckpointed: 1, BlockSince: 1, BlockMix: 2}[b.Found]
	if want == 0 || len(b.Parts) != want {
		return false
	}
	if b.Found == BlockCheckpointed {
		return b.Rewritten > b.Checkpoint && b.Rewritten > synced
	}
	return !slices.ContainsFunc(b.Parts, func(n int) bool { return n <= b.Checkpoint }) &&
		(b.Rewritten == 0 || b.Rewritten > synced)
}

// fault reports that the block holds what no lost write can leave there: also a version
// that a later command had replaced and a sync had covered, and the checkpointed one if
// no later command rewrote it. A version that an earlier start may have written again
// (Redone) is neither: under a later sync it is not decided.
func (b *BlockReport) fault(synced int) bool {
	if b == nil || b.Error != "" {
		return false
	}
	switch b.Found {
	case BlockOlder, BlockForeign:
		return true
	case BlockCheckpointed:
		return b.Rewritten < max(synced, 1)
	case BlockSince, BlockMix:
		return !b.Redone && b.Rewritten > 0 && b.Rewritten < synced
	}
	return false
}

func (b *BlockReport) String() string {
	if b == nil {
		return "nobody looked at the block"
	}
	at := fmt.Sprintf("block %d of %s", b.Block, b.File)
	switch {
	case b.Error != "":
		return "what stood in the block is not decided: " + b.Error
	case b.Found == BlockForeign:
		return at + " holds bytes that the script never put there"
	case b.Found == BlockMix && len(b.Parts) == 2:
		return fmt.Sprintf("%s holds what command %d gave it up to byte %d, then what command %d did (checkpoint after %d)%s", at, b.Parts[0], b.Border, b.Parts[1], b.Checkpoint, b.next())
	case b.Found == BlockCheckpointed && b.Rewritten > 0:
		return fmt.Sprintf("%s stands at the checkpoint (after %d); command %d was the first to rewrite it", at, b.Checkpoint, b.Rewritten)
	case b.Found == BlockCheckpointed:
		return fmt.Sprintf("%s stands at the checkpoint (after %d), and no later command rewrote it", at, b.Checkpoint)
	case len(b.Parts) == 1:
		return fmt.Sprintf("%s holds what command %d gave it (%s; checkpoint after %d)%s", at, b.Parts[0], b.Found, b.Checkpoint, b.next())
	}
	return at + ": an incomplete report"
}

// next names the command that replaced the version found.
func (b *BlockReport) next() string {
	if b.Rewritten == 0 {
		return ""
	}
	return fmt.Sprintf("; command %d was the next to rewrite it", b.Rewritten)
}

// keptWorkspace is the workspace that the next start of a volume takes ("" if none).
// It is read before the start, which may name another one afterwards.
func keptWorkspace(dir string) string {
	raw, err := os.ReadFile(filepath.Join(dir, "workspaces", "REUSE"))
	if err != nil {
		return ""
	}
	return strings.TrimSuffix(string(raw), "\n")
}

// examine looks at the block that a start named when it gave up the workspace kept. It
// returns nil if why is another reason. The start is over by then, but the block is as
// the cut left it: the rebuild writes into a new workspace, and the redo before it
// checks a block before it writes there and gives it its new sum, so a block that it
// refuses is one it has not touched. redone: the start before this one was cut when its redo
// had done one frame (RecoverRedoWrite, Nth 1). It had committed nothing, so that frame is
// the first command after the checkpoint.
func examine(j Job, kept, why string, redone bool) *BlockReport {
	m := rewritten.FindStringSubmatch(why)
	if m == nil {
		return nil
	}
	b := &BlockReport{}
	seq, err := strconv.ParseUint(m[1], 10, 64)
	if err == nil {
		b.Sequence = seq
		b.Block, err = strconv.ParseInt(m[2], 10, 64)
	}
	if err == nil {
		err = b.examine(j, kept)
	}
	if err != nil {
		b.Found, b.Parts, b.Error = "", nil, err.Error()
	}
	b.Redone = redone && (b.Found == BlockSince || b.Found == BlockMix) && slices.Min(b.Parts) == b.Checkpoint+1
	return b
}

func (b *BlockReport) examine(j Job, kept string) error {
	if kept == "" {
		return errors.New("no workspace was kept")
	}
	data := filepath.Join(j.Dir, "workspaces", kept, "data")
	through, err := checkpointed(filepath.Join(data, "index.db"))
	if err != nil {
		return err
	}
	if through >= b.Sequence {
		return fmt.Errorf("the checkpoint holds frame %d already, the redo was at %d", through, b.Sequence)
	}
	commands, err := journalCommands(j.Dir)
	if err != nil {
		return err
	}
	object, versions, err := b.history(j.script(), commands, through)
	if err != nil {
		return err
	}
	a := object.Allocation.String()
	got, err := readBlock(filepath.Join(data, "objects", a[:2], a, "payload"), b.Block)
	if err != nil {
		return err
	}
	sum := sha256.Sum256(got)
	b.SHA256 = hex.EncodeToString(sum[:])
	b.compare(got, versions)
	if b.Rewritten > 0 {
		b.RewrittenAt = commands[b.Rewritten-1].sequence
	}
	return nil
}

// checkpointed is the last journal frame that the index's checkpoint holds.
func checkpointed(path string) (seq uint64, err error) {
	ix, err := index.OpenBolt(path, index.BoltOptions{Layout: index.V2, Existing: true})
	if err != nil {
		return 0, err
	}
	err = ix.View(func(r index.Reader) error {
		raw, ok, err := r.Get(index.Meta, index.StateKey)
		if err != nil || !ok {
			return errors.Join(err, errors.New("the kept index has no readable checkpoint"))
		}
		c, err := index.DecodeCheckpoint(raw)
		seq = c.Through.Frame.Position.Sequence
		return err
	})
	return seq, errors.Join(err, ix.Close())
}

// committed is one command in the journal: the arguments of its mutation and the
// sequence of its commit.
type committed struct {
	sequence uint64
	args     any
}

// journalCommands reads the commands of an untrimmed journal in their order.
func journalCommands(dir string) ([]committed, error) {
	files, err := journalFiles(dir)
	if err != nil {
		return nil, err
	}
	var out []committed
	mutations := map[uint64]any{}
	next := uint64(1)
	for _, p := range files {
		raw, err := os.ReadFile(p)
		if err != nil {
			return nil, err
		}
		gap := false
		wholeFrames(raw, func(r record.Record) {
			gap = gap || r.Header.Sequence != next
			next++
			switch p := r.Payload.(type) {
			case record.Mutation:
				mutations[r.Header.Sequence] = p.Intent.Arguments
			case record.Commit:
				out = append(out, committed{r.Header.Sequence, mutations[p.Mutation.Position.Sequence]})
			}
		})
		if gap {
			return nil, fmt.Errorf("the journal has a gap before frame %d", next)
		}
	}
	return out, nil
}

// version is what a command made of a block.
type version struct {
	command int
	data    []byte
}

// history runs the script beside the journal, which knows the object behind each
// name, and returns every version of the block. It fills in the commands of b.
func (b *BlockReport) history(s *Script, commands []committed, through uint64) (id fsapi.ObjectID, out []version, err error) {
	target := slices.IndexFunc(commands, func(c committed) bool { return c.sequence == b.Sequence })
	if target < 0 {
		return id, nil, fmt.Errorf("frame %d is the commit of no command", b.Sequence)
	}
	id, ok := objectOf(commands[target].args)
	if !ok {
		return id, nil, fmt.Errorf("frame %d writes no file", b.Sequence)
	}
	b.Command = target + 1
	for i, c := range commands {
		o := s.Next()
		if !same(o, c.args) {
			return id, nil, fmt.Errorf("the journal's command %d is not the script's", i+1)
		}
		if c.sequence <= through {
			b.Checkpoint = i + 1
		}
		if i == target {
			b.File = o.Name
		}
		if got, ok := objectOf(c.args); !ok || got != id {
			continue
		}
		v := version{i + 1, blockOf(s.Model()[o.Name], b.Block)}
		if len(out) == 0 || !bytes.Equal(out[len(out)-1].data, v.data) {
			out = append(out, v)
		}
	}
	return id, out, nil
}

// objectOf is the file that a command gives new content; renames and unlinks do not.
func objectOf(args any) (fsapi.ObjectID, bool) {
	switch a := args.(type) {
	case record.Create:
		return a.Object, true
	case record.Write:
		return a.Object, true
	case record.Truncate:
		return a.Object, true
	}
	return fsapi.ObjectID{}, false
}

// same reports that the journal's command is the script's.
func same(o Op, args any) bool {
	switch a := args.(type) {
	case record.Create:
		return o.Kind == "create" && a.Name == o.Name
	case record.Write:
		return o.Kind == "write" && a.Offset == uint64(o.Off) &&
			(bytes.Equal(a.Data, o.Data) || o.Pad && bytes.HasPrefix(o.Data, a.Data))
	case record.Truncate:
		return o.Kind == "truncate" && a.Size == uint64(o.Size)
	case record.Rename:
		return o.Kind == "rename" && a.SourceName == o.Name && a.DestinationName == o.To
	case record.Unlink:
		return (o.Kind == "unlink" || o.Kind == "reap") && a.Name == o.Name
	}
	return false
}

// blockOf is block n of a file, with zeros behind its end, as the store hashes it.
func blockOf(file []byte, n int64) []byte {
	out := make([]byte, storage.BlockSize)
	if at := n * storage.BlockSize; at < int64(len(file)) {
		copy(out, file[at:])
	}
	return out
}

func readBlock(path string, n int64) ([]byte, error) {
	raw, err := os.ReadFile(path)
	return blockOf(raw, n), err
}

// compare finds got among the versions, the newest first, and then among the mixes.
func (b *BlockReport) compare(got []byte, versions []version) {
	base := 0 // the version that the checkpoint holds
	for i, v := range versions {
		if v.command <= b.Checkpoint {
			base = i
		}
	}
	// found is the oldest version that stands in the block.
	found := func(kind string, i int, parts ...int) {
		b.Found, b.Parts = kind, parts
		if i+1 < len(versions) {
			b.Rewritten = versions[i+1].command
		}
	}
	for i := len(versions) - 1; i >= 0; i-- {
		if !bytes.Equal(got, versions[i].data) {
			continue
		}
		kind := BlockSince
		if i < base {
			kind = BlockOlder
		} else if versions[i].command <= b.Checkpoint {
			kind = BlockCheckpointed
		}
		found(kind, i, versions[i].command)
		return
	}
	b.Found = BlockForeign
	// Newer versions first, so that a mix with the checkpointed one is only
	// said if no other explains the block.
	for low := len(versions) - 1; low >= base; low-- {
		for x := low; x < len(versions); x++ {
			for _, p := range [][2]version{{versions[low], versions[x]}, {versions[x], versions[low]}} {
				if at := mixedAt(got, p[0].data, p[1].data); at > 0 {
					found(BlockMix, low, p[0].command, p[1].command)
					b.Border = at
					return
				}
			}
		}
	}
}

// mixedAt is the sector border at which got changes from a to b (0: none).
func mixedAt(got, a, b []byte) int {
	for at := sector; at < len(got); at += sector {
		if bytes.Equal(got[:at], a[:at]) && bytes.Equal(got[at:], b[at:]) {
			return at
		}
	}
	return 0
}
