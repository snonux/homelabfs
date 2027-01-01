package daemoncli

import (
	"bytes"
	"crypto/sha256"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"strconv"
	"strings"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/admin"
	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/txconformance"
)

// rawMounts are the mounts at A and at C as NFS calls without a kernel, so nothing is ever answered from a cache.
type rawMounts struct {
	x *labMounts
	m int // the daemon of this operation
}

var errRawOpen = fmt.Errorf("%w: NFS calls have no open files", txconformance.ErrSkip)

// Do is txconformance.Mounts.
func (r *rawMounts) Do(op txconformance.FileOp) (a txconformance.FileAnswer, err error) {
	r.m = 2 * op.Mount
	as := fsapi.Cred{UID: op.UID, GID: op.GID}
	if op.Do == txconformance.OpSeed || op.Do == txconformance.OpWalk {
		as = fsapi.Cred{}
	}
	r.x.rpc[r.m].as = &as
	defer func() { r.x.rpc[r.m].as = nil }()
	if op.Do == txconformance.OpSeed {
		return a, r.seed(op)
	}
	file, err := r.find(op.Path)
	if err != nil {
		return a, err
	}
	switch op.Do {
	case txconformance.OpWalk:
		err = r.walk(file, "", &a.Entries)
	case txconformance.OpRead:
		a.Data, err = r.bytes(file)
	case txconformance.OpWrite:
		if err = r.sets(file, -1, -1, 0); err == nil {
			err = r.writes(file, op.Data)
		}
	case txconformance.OpChmod:
		err = r.sets(file, int64(op.Mode), -1, -1)
	case txconformance.OpUnlink:
		err = r.onNames(12, op.Path)
	case txconformance.OpRmdir:
		err = r.onNames(13, op.Path)
	case txconformance.OpRename:
		err = r.onNames(14, op.Path, op.Target)
	default:
		err = errRawOpen
	}
	return a, err
}

// call is one NFS call, again while the nodes agree on the next start.
func (r *rawMounts) call(proc uint32, args []byte) ([]byte, error) {
	for end := time.Now().Add(max(r.x.limit, time.Minute)); ; time.Sleep(50 * time.Millisecond) {
		st, body := r.x.nfs(r.m, proc, args)
		if st == 0 {
			return body, nil
		}
		if !comesAgain(st) || time.Now().After(end) {
			return nil, fmt.Errorf("procedure %d at daemon %d: status %d", proc, r.m, st)
		}
	}
}

func (r *rawMounts) find(name string) ([]byte, error) {
	at := r.x.root
	for part := range strings.SplitSeq(name, "/") {
		if part == "" || part == "." {
			continue
		}
		body, err := r.call(3, opaque(opaque(nil, at), []byte(part)))
		if err != nil {
			return nil, fmt.Errorf("%s of %s: %w", part, name, err)
		}
		at = bytes.Clone(body[4 : 4+binary.BigEndian.Uint32(body)])
	}
	return at, nil
}

// onNames is a call about names only: REMOVE, RMDIR or RENAME.
func (r *rawMounts) onNames(proc uint32, names ...string) error {
	var args []byte
	for _, name := range names {
		dir, err := r.find(path.Dir(name))
		if err != nil {
			return err
		}
		args = opaque(opaque(args, dir), []byte(path.Base(name)))
	}
	_, err := r.call(proc, args)
	return err
}

// noSattr changes nothing.
func noSattr() []byte { return make([]byte, 6*4) }

func (r *rawMounts) seed(op txconformance.FileOp) error {
	dir, err := r.find(path.Dir(op.Path))
	if err != nil {
		return err
	}
	where := opaque(opaque(nil, dir), []byte(path.Base(op.Path)))
	var body []byte
	switch op.Kind {
	case fsapi.Directory:
		body, err = r.call(9, append(where, noSattr()...))
	case fsapi.Symlink:
		body, err = r.call(10, opaque(append(where, noSattr()...), []byte(op.Target)))
	default:
		body, err = r.call(8, append(be32(where, 0), noSattr()...))
	}
	if err != nil {
		return err
	}
	file := handleAt(r.x.t, op.Path, body)
	if op.Kind == fsapi.Regular {
		if err := r.writes(file, op.Data); err != nil {
			return err
		}
	}
	mode := int64(op.Mode)
	if op.Kind == fsapi.Symlink {
		mode = -1
	}
	return r.sets(file, mode, int64(op.UID)<<32|int64(op.GID), -1)
}

func (r *rawMounts) writes(file, data []byte) error {
	_, err := r.call(7, opaque(be32(be32(be32(be32(opaque(nil, file), 0), 0), uint32(len(data))), 2), data))
	return err
}

// sets changes what is not negative.
func (r *rawMounts) sets(file []byte, mode, owner, size int64) error {
	args := opaque(nil, file)
	optional := func(v int64, words ...uint32) {
		if v < 0 {
			args = be32(args, 0)
			return
		}
		args = be32(args, 1)
		for _, w := range words {
			args = be32(args, w)
		}
	}
	optional(mode, uint32(mode))
	optional(owner, uint32(owner>>32))
	optional(owner, uint32(owner))
	optional(size, 0, uint32(size))
	_, err := r.call(2, be32(be32(be32(args, 0), 0), 0)) // no times, no guard
	return err
}

func (r *rawMounts) bytes(file []byte) ([]byte, error) {
	body, err := r.call(6, be32(be32(be32(opaque(nil, file), 0), 0), 4096))
	if err != nil {
		return nil, err
	}
	body = body[4+84:]
	return bytes.Clone(body[12 : 12+binary.BigEndian.Uint32(body)]), nil
}

func (r *rawMounts) walk(dir []byte, below string, all *[]txconformance.FileEntry) error {
	names, err := r.names(dir)
	if err != nil {
		return err
	}
	for _, name := range names {
		file, err := r.call(3, opaque(opaque(nil, dir), []byte(name)))
		if err != nil {
			return err
		}
		h := bytes.Clone(file[4 : 4+binary.BigEndian.Uint32(file)])
		attr, err := r.call(1, opaque(nil, h))
		if err != nil {
			return err
		}
		word := func(n int) uint32 { return binary.BigEndian.Uint32(attr[4*n:]) }
		e := txconformance.FileEntry{Path: path.Join(below, name), File: binary.BigEndian.Uint64(attr[52:]), UID: word(3), GID: word(4), Mode: uint16(word(1)), Nlink: uint64(word(2))}
		switch word(0) {
		case 2:
			e.Kind = fsapi.Directory
			err = r.walk(h, e.Path, all)
		case 5:
			e.Kind = fsapi.Symlink
			var text []byte
			if text, err = r.call(5, opaque(nil, h)); err == nil {
				text = text[4+84:]
				e.Contents = string(text[4 : 4+binary.BigEndian.Uint32(text)])
			}
		default:
			e.Kind = fsapi.Regular
			var data []byte
			data, err = r.bytes(h)
			hash := sha256.Sum256(data)
			e.Hash = hash[:]
		}
		if err != nil {
			return err
		}
		*all = append(*all, e)
	}
	return nil
}

// names is one READDIR, enough for the folders of the suite.
func (r *rawMounts) names(dir []byte) (names []string, err error) {
	body, err := r.call(16, be32(append(opaque(nil, dir), make([]byte, 16)...), 8192))
	if err != nil {
		return nil, err
	}
	body = body[4+84+8:]
	for binary.BigEndian.Uint32(body) == 1 {
		n := int(binary.BigEndian.Uint32(body[12:]))
		if name := string(body[16 : 16+n]); name != "." && name != ".." {
			names = append(names, name)
		}
		body = body[16+(n+3)/4*4+8:]
	}
	if binary.BigEndian.Uint32(body[4:]) != 1 {
		return nil, errors.New("a folder of more than one page")
	}
	return names, nil
}

// asksCommand is txconformance.MountSuite.Ask at A.
func (s *txnCluster) asksCommand(number uint64, words ...string) (got admin.Transaction, err error) {
	c := s.configs[0]
	var out bytes.Buffer
	err = Run(s.t.Context(), append([]string{"transaction", "--config", configName(c), "--volume", c.VolumeID, "--number", strconv.FormatUint(number, 10)}, words...), &out, io.Discard)
	return answerOf(number, words, out.Bytes(), err)
}

// answerOf is what the command said. Its end has to say the same: an error if and only if what was asked for did not come about.
func answerOf(number uint64, words []string, out []byte, end error) (got admin.Transaction, err error) {
	if len(bytes.TrimSpace(out)) == 0 {
		return got, errors.Join(end, errors.New("no answer"))
	}
	if err := json.Unmarshal(out, &got); err != nil {
		return got, err
	}
	if want := notDone(admin.TransactionRequest{Do: words[0], Number: number}, got); (want == nil) != (end == nil) {
		return got, fmt.Errorf("%v says %+v, and ends with %v instead of %v", words, got, end, want)
	}
	return got, nil
}

// suitePasses runs the cases of txconformance against daemons that serve two mounts of one volume, and wants a PASS of each but these.
func suitePasses(t *testing.T, s *txconformance.MountSuite, cases []txconformance.Case, skips map[string]string) {
	t.Helper()
	for _, c := range cases {
		start := time.Now()
		r := txconformance.Run(s.Factory, []txconformance.Case{c})[0]
		t.Logf("%s %s %.1f s %s", r.Status, r.Case, time.Since(start).Seconds(), r.Detail)
		why, skip := skips[r.Case]
		if skip != (r.Status == txconformance.Skip) || r.Status == txconformance.Fail || !strings.Contains(r.Detail, why) {
			t.Errorf("%s: %s %s; want a skip: %q", r.Case, r.Status, r.Detail, why)
		}
	}
}

// The cases that no mount and no command can show, and why.
func mountSkips() map[string]string {
	skips := map[string]string{
		"hardlink/locks": "nolock", "negatives/expectations": "names no views", "negatives/another-user": "as the user of the daemon only",
		"negatives/read-only-views": "names no views", "delayed-apply/held-commit-invisible": "no fault injection",
		"delayed-apply/cancel-before-commit": "no fault injection", "closure-recovery/crash-after-decision": "no fault injection",
		"cache/mmap-across-restart": "no fault injection",
	}
	return skips
}

// The cases of txconformance on one volume with a mount at A and one at C, over real daemons and NFS calls. The kernels are in TestTransactionSuiteThreeVMs.
func TestTransactionSuiteOverTwoMounts(t *testing.T) {
	x, s := mountTransactions(t, txnServeOptions())
	suite := &txconformance.MountSuite{Mounts: &rawMounts{x: x}, Ask: s.asksCommand, Budget: 40 * time.Second,
		Asker: fsapi.Cred{UID: uint32(os.Geteuid()), GID: uint32(os.Getegid())}}
	skips := mountSkips()
	skips["hardlink/open-unlink"] = "no open files"
	if os.Geteuid() == 0 {
		skips["negatives/permissions"] = "root"
	}
	suitePasses(t, suite, txconformance.Cases(), skips)
	x.neverOver()
}
