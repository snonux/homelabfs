package olddir

import (
	"encoding/hex"
	"errors"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"

	"git.buetow.org/homelabfs/internal/cluster"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/normalnode"
	"git.buetow.org/homelabfs/internal/origintxn/keepstore"
	"git.buetow.org/homelabfs/internal/recovery/nextview"
	"git.buetow.org/homelabfs/internal/recovery/participant"
	"git.buetow.org/homelabfs/internal/recovery/promise"
	"git.buetow.org/homelabfs/internal/recovery/rollback"
	"git.buetow.org/homelabfs/internal/recovery/transition"
	"git.buetow.org/homelabfs/internal/snapshot/book"
)

const (
	bookName = "snapshot-records.log"
	oldBook  = "snapshot-barrier.log"
	tmp      = ".tmp"
	// Retire keeps the kind 19 of a retirement as <keptPrefix><transition><keptSuffix>. It belongs to the mark.
	keptPrefix, keptSuffix = "rolled-back-", ".hfsn"
)

// plain are the files and trees that name nothing which has to be told: the launches are read from their names, a formation has its own reader,
// and the records of the etcd gate and the floors of the guests name an authority, a launch or a guest that is known from elsewhere.
var plain = []string{"node.json" + tmp, "cluster.json", "cluster.json" + tmp, "incarnations", "launch-order-v1", "formation-v1", "journal-ends-v1", "journal-ends-v1" + tmp,
	"replication-admin.audit.jsonl", bookName + ".pin-doubt", cluster.FillDoneName, participant.GateDirectory, participant.FloorDirectory}

func isPlain(name string) bool {
	return slices.Contains(plain, name) || strings.HasPrefix(name, "admin-") && strings.HasSuffix(name, ".audit.jsonl")
}

func isMark(name string) bool {
	return name == cluster.ShutMarkName || name == cluster.ShutMarkName+tmp || strings.HasPrefix(name, keptPrefix) && strings.HasSuffix(name, keptSuffix+tmp)
}

func (r *reader) readControl() error {
	entries, err := os.ReadDir(r.h.d.Control)
	if err != nil {
		return unread(r.h.d.Control, err)
	}
	for _, e := range entries {
		if err := r.entry(e); err != nil {
			return err
		}
	}
	return nil
}

func (r *reader) entry(e fs.DirEntry) error {
	base, name := e.Name(), filepath.Join(r.h.d.Control, e.Name())
	if e.Type()&fs.ModeSocket != 0 {
		r.s.LeftOut = append(r.s.LeftOut, base)
		return nil
	}
	switch {
	case base == journalName || isMark(base) || slices.Contains(r.h.d.Named, name):
		return nil
	case base == "node.json": // it counts as it was before a shut
		raw := r.h.stopped.NodeJSON()
		sum := sha(raw)
		r.files = append(r.files, line(base, int64(len(raw)), sum[:]))
		return nil
	case strings.HasPrefix(base, keptPrefix) && strings.HasSuffix(base, keptSuffix):
		return r.keptLoss(base, name)
	case filepath.Dir(r.h.d.Authority) == r.h.d.Control && r.isAuthority(base):
		return r.authorityFile(base, name)
	case base == bookName || base == oldBook:
		return r.book(base, name)
	case base == promise.Directory:
		return r.promiseStore(name)
	case base == participant.JoinDirectory:
		return r.tree(name, r.join)
	case base == normalnode.ReportSealDirectory:
		return r.tree(name, r.reportSeal)
	case base == participant.Directory || base == participant.AskDirectory:
		return r.attempts(name, participant.CheckDir)
	case base == transition.Directory:
		return r.attempts(name, transition.CheckDir)
	case base == normalnode.TransactionsDirectory:
		return r.transactions(name)
	case isPlain(base):
		return r.tree(name, r.note)
	}
	return unread(name, errors.New("this version does not know the name. If it is no part of HomelabFS, move it out of the control directory"))
}

// isAuthority knows the authority file and what lies beside it under a longer name.
func (r *reader) isAuthority(base string) bool {
	return base == filepath.Base(r.h.d.Authority) || strings.HasPrefix(base, filepath.Base(r.h.d.Authority)+".") || strings.HasPrefix(base, ".authority-install-")
}

func (r *reader) authorityFile(as, name string) error {
	raw, err := r.read(&r.files, as, name)
	if err != nil {
		return err
	}
	if err := r.authorityData(strings.TrimPrefix(filepath.Base(name), filepath.Base(r.h.d.Authority)), raw); err != nil {
		return unread(name, err)
	}
	return nil
}

// authorityData takes the file that has suffix behind the name of the authority (internal/normalnode: successor_file.go, successor_base.go,
// successor_activated.go, installer_replace.go, restored.go).
func (r *reader) authorityData(suffix string, raw []byte) error {
	kind, id, _ := strings.Cut(strings.TrimPrefix(suffix, "."), "-")
	var hash record.Hash
	if n, err := hex.Decode(hash[:], []byte(id[:min(len(id), 2*len(hash))])); err != nil || n != len(hash) {
		hash = record.Hash{}
	}
	switch {
	case suffix == "" || kind == "successor" && hash != record.Hash{} || kind == "replaced":
		a, err := r.named.authority(raw)
		if err != nil {
			return err
		}
		if h, err := record.NormalAuthorityHash(a); err != nil || kind == "successor" && h != hash || kind == "replaced" && hex.EncodeToString(h[:8]) != id {
			return errors.Join(errors.New("it is another authority than its name says"), err)
		}
		r.s.Authorities = append(r.s.Authorities, raw)
		r.installed = r.installed || suffix == ""
		return nil
	case kind == "base" && hash != record.Hash{}:
		return r.base(hash, raw)
	case kind == "rollback" && hash != record.Hash{}:
		return r.start(raw)
	case suffix == ".activation":
		body, ok := splitSum(raw)
		a, err := record.DecodeSeenActivation(body)
		if err != nil || !ok {
			return errors.Join(errors.New("it is no whole activation"), err)
		}
		r.named.value(a)
		r.s.Kept = &a
		return nil
	case strings.HasPrefix(suffix, ".authority-install-"), strings.HasPrefix(id, "tmp-"), strings.HasPrefix(id, "new-"):
		_, _ = r.named.authority(raw) // a write that did not end; often it is whole all the same
		return nil
	}
	return errors.New("this version does not know the name")
}

// base takes what the authority successor began with: the view of the two disks, or with transactions the evidence and a start
// (internal/normalnode: successor_runs_base.go). Both are in the stores of the node too, unless a person brought the file and no daemon took it yet.
func (r *reader) base(successor record.Hash, raw []byte) error {
	if keepstore.IsHandover(raw) {
		t, start, err := keepstore.Handed(r.ctx, raw, successor)
		if err != nil {
			return err
		}
		if t != nil {
			r.named.carrier(*t)
		}
		if start != nil {
			r.named.value(*start)
		}
		return nil
	}
	v, err := nextview.ReadBase(raw, successor)
	if err != nil {
		return err
	}
	through, cut := v.Through()
	r.named.value(v.Old())
	r.named.value(v.Inherited())
	r.named.value(cut)
	h, err := record.NormalAuthorityHash(v.Old())
	r.named.count(h, through, "base")
	return err
}

func (r *reader) start(raw []byte) error {
	s, err := rollback.DecodeStart(raw)
	if err != nil {
		return err
	}
	for _, p := range s.Predecessors {
		if _, err := r.named.authority(p); err != nil {
			return err
		}
	}
	for _, f := range [][]byte{s.Open, s.Loss} {
		if _, err := r.named.frame(f); err != nil {
			return err
		}
	}
	return nil
}

// book reads the live book of the snapshot sets.
func (r *reader) book(base, name string) error {
	raw, err := r.read(&r.files, base, name)
	if err != nil {
		return err
	}
	if base == oldBook {
		if len(raw) > 0 {
			return unread(name, errors.New("the book of an older version has records in it"))
		}
		return nil
	}
	k, err := book.Read(r.ctx, r.h.control, base, record.Launch{Node: r.h.d.Node, Incarnation: r.s.Launches[0]}, r.h.d.Cluster, r.h.d.Volume)
	if err != nil {
		return unread(name, err)
	}
	for _, f := range k.Frames {
		if _, err := r.named.frame(f); err != nil {
			return unread(name, err)
		}
	}
	for _, d := range k.Decisions {
		r.named.value(d)
	}
	r.named.epoch = max(r.named.epoch, k.Epoch)
	return nil
}

func (r *reader) promiseStore(name string) error {
	return r.tree(name, func(as, name string) error {
		list := &r.promises
		if base := filepath.Base(name); strings.HasPrefix(base, "retired.") {
			list = new([]string) // a shut changes nothing in the digest, and a retirement neither
		}
		raw, err := r.read(list, as, name)
		if err != nil {
			return err
		}
		e, err := promise.DecodeFile(as, raw)
		if err != nil {
			return unread(name, err)
		}
		r.named.generations[e.Generation] = true
		r.named.epoch = max(r.named.epoch, e.Epoch)
		if e.Promise != nil {
			r.named.value(*e.Promise)
		}
		if e.Retired != nil {
			r.retired = append(r.retired, retirement{*e.Retired, name})
		}
		return nil
	})
}

// join takes fence-join-v1/<cluster>/<authority>/<launch>: which daemons joined an authority, of all nodes.
func (r *reader) join(as, name string) error {
	raw, err := r.read(&r.files, as, name)
	if err != nil || strings.HasSuffix(name, tmp) {
		return err
	}
	j, err := participant.DecodeJoin(r.h.d.Cluster, raw)
	if err == nil && hex.EncodeToString(j.Authority[:]) != filepath.Base(filepath.Dir(name)) {
		err = errors.New("it is of another authority than its directory says")
	}
	if err == nil && j.Daemon.Node == r.h.d.Node {
		err = r.launched(name, j.Daemon.Incarnation)
	}
	if err != nil {
		return unread(name, err)
	}
	r.s.Joined = append(r.s.Joined, rollback.StatedJoin{Authority: j.Authority, Launch: j.Daemon})
	return nil
}

func (r *reader) reportSeal(as, name string) error {
	raw, err := r.read(&r.files, as, name)
	if err != nil {
		return err
	}
	frames, _, err := normalnode.ReadReportSeal(filepath.Base(filepath.Dir(name)), filepath.Base(name), raw)
	for _, f := range frames {
		if err == nil {
			_, err = r.named.frame(f)
		}
	}
	if err != nil {
		return unread(name, err)
	}
	return nil
}

// attempts reads the logs of the takeovers. A record that is missing may have named something, so check sees each directory as a whole.
func (r *reader) attempts(name string, check func(dir string, files map[string][]byte) error) error {
	found := map[string]map[string][]byte{}
	err := r.tree(name, func(as, name string) error {
		raw, err := r.read(&r.files, as, name)
		if err != nil {
			return err
		}
		dir := path.Dir(as)
		if found[dir] == nil {
			found[dir] = map[string][]byte{}
		}
		found[dir][path.Base(as)] = raw
		return nil
	})
	if err != nil {
		return err
	}
	for dir, files := range found {
		if err := check(dir, files); err != nil {
			return unread(filepath.Join(r.h.d.Control, dir), err)
		}
		for base, raw := range files {
			if strings.HasSuffix(base, tmp) {
				continue
			}
			v, err := decodeLog(dir, raw)
			if err != nil {
				return unread(filepath.Join(r.h.d.Control, dir, base), err)
			}
			r.named.carrier(v)
		}
	}
	return nil
}

func decodeLog(dir string, raw []byte) (any, error) {
	switch top, _, _ := strings.Cut(dir, "/"); top {
	case participant.Directory:
		return participant.DecodeAnswer(raw)
	case participant.AskDirectory:
		return participant.DecodeAsk(raw)
	default:
		return transition.Decode(raw)
	}
}
