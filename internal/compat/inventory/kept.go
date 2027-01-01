package inventory

import (
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"strings"

	"git.buetow.org/homelabfs/internal/compat"
	"git.buetow.org/homelabfs/internal/journal/record"
)

// SurfaceKept is what a node that can take part in a takeover keeps beside its frames: promises, answers, asks, logs, joins,
// floors, checkpoints, starts and the files beside its authority (Versioning, S30).
const SurfaceKept = "S30"

// keptHead is how this build reads the files with one mark: the major, and the highest minor. narrow are two numbers of 16 bits behind the
// mark, else it is one of 32 bits. No reader takes a file whose numbers it does not know, so a later format is refused here as it is
// there, but before this start has written anything.
type keptHead struct {
	major, minor uint32
	narrow       bool
}

// keptHeads are the marks of eight bytes that have a version behind them. A new kind of file, or a higher version, needs its line here; the
// test of the daemon that walks a volume behind two takeovers shows a missing one.
var keptHeads = map[string]keptHead{
	"HFSNPRM\x00": {1, 0, true},  // a promise
	"HFSNPRC\x00": {1, 0, true},  // its counter
	"HFSNPRR\x00": {1, 0, true},  // a promise of a volume that was rolled back
	"HFSNTPA\x00": {1, 0, true},  // an answer to a controller
	"HFSNASK\x00": {1, 2, true},  // what a controller asked
	"HFSNTRX\x00": {1, 0, true},  // the log of a takeover
	"HFSNFRQ\x00": {1, 0, true},  // the state of the etcd gate
	"HFSNFCL\x00": {1, 0, true},  // its end
	"HFSNFLO\x00": {1, 0, true},  // the floor of a guest
	"HFSNJOI\x00": {1, 0, true},  // a join record
	normalObject:  {3, 0, true},  // an authority, the manifest of a checkpoint; that of a mixed one is 3.5
	"HFSNRCLM":    {1, 0, false}, // the intent of a trim
	"HFSNARCH":    {1, 0, false}, // an archive
	"HFSNSTGI":    {1, 0, false}, // a stage of a copy: its intent,
	"HFSNSTGD":    {1, 0, false}, // its end
	"HFSNROOT":    {1, 0, false}, // and the pointer to it
	"HFSNBASE":    {4, 0, false}, // the baseline of a checkpoint; 1 to 4
	"HFSNCLMS":    {1, 0, false}, // its claims
	"HFSNCURR":    {1, 0, false}, // its pointer
}

// keptMarks are marks that have the version in their eighth byte, with the lowest and the highest one that this build reads.
var keptMarks = map[string][2]byte{
	"HFSKEPT": {1, 1}, "HFSAGRE": {1, 1}, "HFSTAKE": {2, 3}, "HFSSTRT": {1, 1}, "HFSHAND": {1, 1}, "HFSBGIN": {1, 2},
	"HFSOPER": {1, 1}, // the operations of a mixed checkpoint
}

const baseMark = "HOMELABFS-SUCCESSOR-BASE/"

// keptSealSuffix is that of the seal of a report: frames, each behind its length.
const keptSealSuffix = ".seal"

// ClassifyKept classifies one file that is no frame of a journal. A file without a version says so in its detail: only its owner can judge it. A
// file with a mark of HomelabFS that this build does not know is of a later one.
func ClassifyKept(root fs.FS, p string, caps Capabilities) (Finding, error) {
	f := Finding{Path: p, Surface: SurfaceKept, Family: compat.FamilyNormal}
	if !caps.Has(Normal3) {
		unsupported(&f, "needs a normal3 reader")
		return f, nil
	}
	if strings.HasSuffix(p, keptSealSuffix) {
		err := classifyKeptSeal(root, &f)
		return f, err
	}
	head, err := readHead(root, p, 32)
	if err != nil {
		return f, err
	}
	f.Outcome, f.Detail = compat.OutcomeSupported, "no version in it; its owner checks it"
	if rest, ok := strings.CutPrefix(string(head), baseMark); ok {
		if f.Major = 1; !strings.HasPrefix(rest, "1\n") {
			unsupported(&f, "a later form of the base of a successor")
		}
		return f, nil
	}
	if len(head) < 8 || string(head[:3]) != "HFS" {
		return f, nil
	}
	mark := string(head[:8])
	if of, ok := keptMarks[mark[:7]]; ok {
		f.Major = uint16(mark[7])
		keptVersion(&f, mark[:7], mark[7] >= of[0] && mark[7] <= of[1])
		return f, nil
	}
	if len(head) < 12 { // it ends before its version
		return f, nil
	}
	if mark == normalMagic { // an archive of a stream; its owner reads each frame
		f.Major, f.Minor = binary.BigEndian.Uint16(head[8:]), binary.BigEndian.Uint16(head[10:])
		keptVersion(&f, mark, f.Major == record.NormalMajor)
		return f, nil
	}
	of, ok := keptHeads[mark]
	switch {
	case !ok:
		unsupported(&f, fmt.Sprintf("the mark %q is of no file that this build knows", mark))
	case of.narrow:
		f.Major, f.Minor = binary.BigEndian.Uint16(head[8:]), binary.BigEndian.Uint16(head[10:])
		keptVersion(&f, mark, uint32(f.Major) == of.major && uint32(f.Minor) <= of.minor || record.MixedCheckpoint(head))
	default:
		v := binary.BigEndian.Uint32(head[8:])
		f.Major = uint16(min(v, 1<<16-1)) //nolint:gosec // bounded
		keptVersion(&f, mark, v >= 1 && v <= of.major)
	}
	return f, nil
}

func keptVersion(f *Finding, mark string, known bool) {
	mark = strings.TrimRight(mark, "\x00")
	if !known {
		unsupported(f, fmt.Sprintf("%s %d.%d is not a version that this build reads", mark, f.Major, f.Minor))
		return
	}
	f.Outcome, f.Detail = compat.OutcomeSupported, mark+"; its owner checks the rest"
}

// classifyKeptSeal decodes each frame of a seal: it was about to be written into the journal.
func classifyKeptSeal(root fs.FS, f *Finding) (err error) {
	file, err := root.Open(f.Path)
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, file.Close()) }()
	for n := 0; ; n++ {
		var size [4]byte
		switch _, err := io.ReadFull(file, size[:]); {
		case err == io.EOF && n > 0:
			f.Outcome, f.Detail = compat.OutcomeSupported, fmt.Sprintf("%d frames accepted", n)
			return nil
		case err == io.EOF || err == io.ErrUnexpectedEOF:
			corrupt(f, "it ends within a frame")
			return nil
		case err != nil:
			return err
		}
		frame, err := nextFrame(file)
		if err != nil || uint32(len(frame)) != binary.BigEndian.Uint32(size[:]) { //nolint:gosec // at most MaxFrame
			if err != nil && !isFormatError(err) && err != io.EOF {
				return err
			}
			corrupt(f, fmt.Sprintf("frame %d is not whole", n))
			return nil
		}
		res := ClassifyFrame(Normal3, frame)
		if f.Major, f.Minor = res.Major, res.Minor; res.Outcome != compat.OutcomeSupported {
			f.Outcome, f.Detail = res.Outcome, fmt.Sprintf("frame %d: %s", n, res.Detail)
			return nil
		}
	}
}
