//go:build unix

package txconformance

import (
	"bytes"
	"crypto/sha256"
	"encoding/binary"
	"errors"
	"fmt"
	"maps"
	"path"
	"slices"
	"strings"
	"sync"
	"time"

	"git.buetow.org/homelabfs/internal/admin"
	"git.buetow.org/homelabfs/internal/fsapi"
)

// MountSuite runs the cases on one real volume that is mounted twice, for instance at two nodes. The fixture's volumes are folders of it:
// VolumeOne is seen and changed through the first mount and VolumeTwo through the second, and the transactions between them are asked for
// with the command homelabfs transaction. Each case has numbers of its own, and finds the fixture as new: what the case before moved, linked,
// wrote and removed is put back with ordinary changes. A lab volume has room for about 45 files in its whole life, too few for a fixture per case.
//
// What it cannot say, a case skips: read-only views, expected objects and revisions, another user, and faults inside the service. What it
// fills in itself, so that no case proves it: the decision, the positions and the replaced object in a receipt, as the command gives none.
type MountSuite struct {
	Mounts Mounts
	// Ask is the command with this number: rename [--replace] FROM TO, link FROM TO, status, cancel, retire. An answer is no error, whatever it says.
	Ask func(number uint64, words ...string) (admin.Transaction, error)
	// Asker is the user whom Ask has the rights of. He owns what the fixture gives to User.
	Asker fsapi.Cred
	// Budget is how long one command may take.
	Budget time.Duration
	cases  int
	places map[uint64]string // where the fixture has each file, by the number that the mounts give it
}

// suiteFolder holds the folders of the volumes.
const suiteFolder = "suite"

// perCase is how many numbers a case has. unknownAndRetired asks for the 99th.
const perCase = 100

var mountFolders = map[fsapi.UUID]struct {
	mount int
	name  string
}{VolumeOne: {0, "one"}, VolumeTwo: {1, "two"}}

// Next is a number above those of the cases that ran.
func (s *MountSuite) Next() uint64 { return uint64(s.cases)*perCase + 1 } //nolint:gosec // a small count

type mountTarget struct {
	*MountSuite
	base   uint64
	seeded bool

	mu      sync.Mutex
	objects map[uint64]fsapi.ObjectID // by the number that the mounts give a file
	claims  map[uint64]fsapi.Digest
	results map[uint64]fsapi.CommittedResult
	broken  error
}

// Factory is a Factory.
func (s *MountSuite) Factory(fx Fixture) (Target, error) {
	t := &mountTarget{MountSuite: s, base: uint64(s.cases) * perCase, //nolint:gosec // a small count
		objects: map[uint64]fsapi.ObjectID{}, claims: map[uint64]fsapi.Digest{}, results: map[uint64]fsapi.CommittedResult{}}
	s.cases++
	if t.base > 0 { // the numbers of the case before are over
		if err := t.givesUp(); err != nil {
			return nil, err
		}
	}
	if err := t.seed(fx); err != nil {
		return nil, fmt.Errorf("seed: %w", err)
	}
	return t, nil
}

// givesUp retires the numbers of the case before, which changes no file.
func (t *mountTarget) givesUp() error {
	before, err := t.look(1)
	for end := time.Now().Add(t.MountSuite.Budget); err == nil && hides(before) && time.Now().Before(end); time.Sleep(100 * time.Millisecond) {
		before, err = t.look(1) // the client is still removing a file that was open
	}
	if err != nil {
		return err
	}
	if got, err := t.asks(t.base, admin.TransactRetire); err != nil || got.State != admin.TransactionRetired || got.RetiredThrough != t.base {
		return fmt.Errorf("give up the numbers up to %d: %+v, %w", t.base, got, err)
	}
	after, err := t.look(0)
	if err != nil {
		return err
	}
	return sameLooks(before, after)
}

func hides(look map[string]FileEntry) bool {
	for name := range look {
		if strings.HasPrefix(path.Base(name), HiddenName) {
			return true
		}
	}
	return false
}

func sameLooks(a, b map[string]FileEntry) error {
	for _, name := range slices.Sorted(maps.Keys(a)) {
		if fmt.Sprint(a[name]) != fmt.Sprint(b[name]) {
			return fmt.Errorf("two looks differ: %+v and %+v", a[name], b[name])
		}
	}
	if len(a) != len(b) {
		return fmt.Errorf("two looks differ: %v and %v", slices.Sorted(maps.Keys(a)), slices.Sorted(maps.Keys(b)))
	}
	return nil
}

// place is one thing of the fixture with its path below suiteFolder.
type place struct {
	mount int
	path  string
	node  Node
}

func placesOf(fx Fixture) []place {
	folder := Node{Kind: fsapi.Directory, UID: RootUID, GID: RootGID, Mode: 0o755}
	all := []place{{0, "", folder}}
	for _, v := range fx.Volumes {
		at, ok := mountFolders[v.Volume]
		if !ok && len(v.Nodes) == 0 {
			continue
		}
		all = append(all, place{at.mount, at.name, folder})
		for _, n := range v.Nodes {
			all = append(all, place{at.mount, path.Join(at.name, n.Path), n})
		}
	}
	return all
}

// seed makes the fixture, or puts it back.
func (t *mountTarget) seed(fx Fixture) error {
	places := placesOf(fx)
	first := t.places == nil
	if first {
		t.places = map[uint64]string{}
	} else if err := t.clear(places); err != nil {
		return fmt.Errorf("put back: %w", err)
	}
	var there map[string]FileEntry
	if !first {
		var err error
		if there, err = t.look(0); err != nil {
			return err
		}
	}
	for _, p := range places {
		e, ok := there[p.path]
		if p.path == "" && !first {
			continue
		}
		if err := t.restore(p, e, ok); err != nil {
			return fmt.Errorf("%s: %w", p.path, err)
		}
	}
	there, err := t.look(0)
	clear(t.places)
	for _, p := range places {
		t.places[there[p.path].File] = p.path
	}
	return err
}

// restore makes p, or gives it its bytes and mode again where a case changed them.
func (t *mountTarget) restore(p place, e FileEntry, ok bool) error {
	who := t.user(fsapi.Cred{UID: p.node.UID, GID: p.node.GID})
	op := FileOp{Mount: p.mount, Path: path.Join(suiteFolder, p.path), UID: who.UID, GID: who.GID, Kind: p.node.Kind, Mode: p.node.Mode, Data: []byte(p.node.Data), Target: p.node.Target}
	var err error
	if !ok {
		op.Do = OpSeed
		_, err = t.Mounts.Do(op)
		return err
	}
	if hash := sha256.Sum256(op.Data); e.Kind == fsapi.Regular && !bytes.Equal(e.Hash, hash[:]) {
		op.Do = OpWrite
		_, err = t.Mounts.Do(op)
	}
	if err == nil && e.Mode != p.node.Mode && e.Kind != fsapi.Symlink {
		op.Do = OpChmod
		_, err = t.Mounts.Do(op)
	}
	return err
}

// clear moves what the fixture had back to where it was, and removes every other name.
func (t *mountTarget) clear(places []place) error {
	for range 4 * len(places) { // each turn mends one name
		there, err := t.look(0)
		if err != nil {
			return err
		}
		op := t.mends(there)
		if op.Do == "" {
			return nil
		}
		op.Path = path.Join(suiteFolder, op.Path)
		if _, err := t.Mounts.Do(op); err != nil {
			return fmt.Errorf("%s %s: %w", op.Do, op.Path, err)
		}
	}
	return errors.New("no end of it")
}

// mends is the next change that brings the names back, an empty one behind the last. What the fixture has goes home first, the folders before
// what belongs into them.
func (t *mountTarget) mends(there map[string]FileEntry) FileOp {
	names := slices.Sorted(maps.Keys(there))
	slices.SortStableFunc(names, func(a, b string) int { return strings.Compare(t.places[there[a].File], t.places[there[b].File]) })
	extra := ""
	for _, name := range names {
		home, known := t.places[there[name].File]
		if known && home == name {
			continue
		}
		if _, taken := there[home]; known && !taken {
			return FileOp{Do: OpRename, Path: name, Target: path.Join(suiteFolder, home)}
		}
		extra = name
	}
	switch {
	case extra == "":
		return FileOp{}
	case there[extra].Kind == fsapi.Directory:
		return FileOp{Do: OpRmdir, Path: extra}
	}
	return FileOp{Do: OpUnlink, Path: extra}
}

// look is every name below suiteFolder, as one mount shows it. A name in another place of the volume is an error.
func (t *mountTarget) look(mount int) (map[string]FileEntry, error) {
	a, err := t.Mounts.Do(FileOp{Do: OpWalk, Mount: mount})
	if err != nil {
		return nil, fmt.Errorf("mount %d: %w", mount, err)
	}
	all := map[string]FileEntry{}
	for _, e := range a.Entries {
		if e.Path == suiteFolder {
			continue
		}
		name, inside := strings.CutPrefix(e.Path, suiteFolder+"/")
		if top, _, _ := strings.Cut(name, "/"); !inside || top != mountFolders[VolumeOne].name && top != mountFolders[VolumeTwo].name {
			return nil, fmt.Errorf("mount %d shows %q, which nobody made", mount, e.Path)
		}
		e.Path = name
		all[name] = e
	}
	return all, nil
}

// user puts the asker in the place of User.
func (t *mountTarget) user(c fsapi.Cred) fsapi.Cred {
	if c.UID == User.UID {
		return t.Asker
	}
	return c
}

// Snapshot looks at both folders through both mounts, which have to show the same. The one that is not at the node of the command is first: it may
// not need the time of a look to learn of a change.
func (t *mountTarget) Snapshot() (State, error) {
	if err := t.Broken(); err != nil {
		return State{}, err
	}
	var looks [2]map[string]FileEntry
	for _, m := range []int{1, 0} {
		var err error
		if looks[m], err = t.look(m); err != nil {
			return State{}, err
		}
	}
	if err := sameLooks(looks[0], looks[1]); err != nil {
		return State{}, fmt.Errorf("the two mounts: %w", err)
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.state(looks[0])
}

// state is what a look shows. The caller holds t.mu.
func (t *mountTarget) state(look map[string]FileEntry) (State, error) {
	s := State{Entries: map[VolumePath]fsapi.ObjectID{}, Objects: map[fsapi.ObjectID]ObjectState{}}
	hidden := map[uint64]uint64{} // names that a client keeps for a removed file that is open: no names of the file, but it lives
	for name, e := range look {
		if strings.HasPrefix(path.Base(name), HiddenName) {
			hidden[e.File]++
		}
	}
	for name, e := range look {
		folder, below, _ := strings.Cut(name, "/")
		if below == "" {
			continue // one of the two folders
		}
		volume := VolumeOne
		if folder == mountFolders[VolumeTwo].name {
			volume = VolumeTwo
		}
		id, ok := t.objects[e.File]
		if !ok {
			if t.seeded {
				return s, fmt.Errorf("%s is a file that nobody made: %+v", name, e)
			}
			id = fsapi.ObjectID{Home: volume, Allocation: volume}
			binary.BigEndian.PutUint64(id.Allocation[1:], e.File)
			t.objects[e.File] = id
		}
		o := ObjectState{Kind: e.Kind, UID: e.UID, GID: e.GID, Mode: e.Mode, Nlink: e.Nlink - hidden[e.File], Symlink: e.Contents}
		if o.UID == t.Asker.UID && o.GID == t.Asker.GID {
			o.UID, o.GID = User.UID, User.GID
		}
		copy(o.Hash[:], e.Hash)
		s.Objects[id] = o
		if !strings.HasPrefix(path.Base(name), HiddenName) {
			s.Entries[VolumePath{volume, below}] = id
		}
	}
	t.seeded = true
	return s, nil
}

// Says is Narrow.
func (t *mountTarget) Says(spec fsapi.TransactionSpec, cred fsapi.Cred) error {
	simple := fsapi.TransactionSpec{Version: fsapi.TransactionVersion, ID: spec.ID, Operation: spec.Operation, Replacement: spec.Replacement,
		Source: spec.Source, Destination: spec.Destination}
	for _, e := range []fsapi.Endpoint{spec.Source, spec.Destination} {
		if v, _ := DefaultFixture().Volume(e.Volume); e.View != v.RWView {
			return fmt.Errorf("%w: the command names no views", ErrSkip)
		}
	}
	switch {
	case fmt.Sprintf("%+v", spec) != fmt.Sprintf("%+v", simple):
		return fmt.Errorf("%w: the command has no expected objects or revisions", ErrSkip)
	case cred.UID != User.UID:
		return fmt.Errorf("%w: the command asks as the user of the daemon only", ErrSkip)
	}
	return nil
}

// AllRights is Rooted.
func (t *mountTarget) AllRights() error {
	if t.Asker.UID == 0 {
		return fmt.Errorf("%w: the daemon runs as root, whom no mode refuses", ErrSkip)
	}
	return nil
}

// Budget is Slow. One Execute may meet another one that the node is busy with.
func (t *mountTarget) Budget() time.Duration { return 3 * t.MountSuite.Budget }

// Broken is an error that no outcome can carry: the command could not be run, or said what it never may.
func (t *mountTarget) Broken() error {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.broken
}

func (t *mountTarget) breaks(err error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.broken = errors.Join(t.broken, err)
}

func pathInVolume(e fsapi.Endpoint) string {
	return "/" + path.Join(append([]string{suiteFolder, mountFolders[e.Volume].name}, e.Components...)...)
}

// RegisterSession is TransactionService. All runs of the command share one session, which the first one makes.
func (t *mountTarget) RegisterSession(r fsapi.SessionRequest) *fsapi.Completion[fsapi.SessionOutcome] {
	return complete(fsapi.SessionOutcome{Session: r.Session(), State: fsapi.SessionReady})
}

// Execute is TransactionService. It returns before the command has ended.
func (t *mountTarget) Execute(r fsapi.ExecuteRequest) *fsapi.Completion[fsapi.TransactionOutcome] {
	original := r.Original()
	spec := original.Spec()
	words := []string{admin.TransactRename}
	if spec.Operation == fsapi.Link {
		words[0] = admin.TransactLink
	}
	if spec.Replacement == fsapi.Replace {
		words = append(words, "--replace")
	}
	words = append(words, pathInVolume(spec.Source), pathInVolume(spec.Destination))
	c := fsapi.NewCompletion[fsapi.TransactionOutcome]()
	go func() {
		replaced := t.standsAt(spec)
		finish(c, t.outcome(spec.ID, original.Digest(), replaced, words...))
	}()
	return c
}

// standsAt is what a committed rename replaces, or nil. Only this suite changes the folders, and no two different requests at once with Replace.
func (t *mountTarget) standsAt(spec fsapi.TransactionSpec) *fsapi.ObjectID {
	if spec.Replacement != fsapi.Replace {
		return nil
	}
	there, err := t.look(0)
	if err != nil {
		t.breaks(err)
		return nil
	}
	file := func(e fsapi.Endpoint) uint64 {
		return there[strings.TrimPrefix(pathInVolume(e), "/"+suiteFolder+"/")].File
	}
	from, to := file(spec.Source), file(spec.Destination)
	if to == 0 || from == to {
		return nil
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	id := t.objects[to]
	return &id
}

// GetStatus is TransactionService.
func (t *mountTarget) GetStatus(r fsapi.IdentityRequest) *fsapi.Completion[fsapi.TransactionOutcome] {
	return complete(t.outcome(r.ID(), fsapi.Digest{}, nil, admin.TransactStatus))
}

// Cancel is TransactionService.
func (t *mountTarget) Cancel(r fsapi.IdentityRequest) *fsapi.Completion[fsapi.TransactionOutcome] {
	return complete(t.outcome(r.ID(), fsapi.Digest{}, nil, admin.TransactCancel))
}

// RetireSession is TransactionService.
func (t *mountTarget) RetireSession(r fsapi.RetirementRequest) *fsapi.Completion[fsapi.SessionOutcome] {
	out := fsapi.SessionOutcome{Session: r.Session(), State: fsapi.SessionReady}
	got, err := t.asks(t.base+r.Through(), admin.TransactRetire)
	if err == nil && (got.State != admin.TransactionRetired || got.RetiredThrough != t.base+r.Through()) {
		err = fmt.Errorf("retire: %+v", got)
	}
	if err != nil {
		t.breaks(err)
	} else {
		out.RetiredThrough = got.RetiredThrough - t.base
	}
	return complete(out)
}

// asks runs the command, again while the node is busy with another one.
func (t *mountTarget) asks(number uint64, words ...string) (admin.Transaction, error) {
	for end := time.Now().Add(t.MountSuite.Budget); ; time.Sleep(20 * time.Millisecond) {
		got, err := t.Ask(number, words...)
		if err == nil && got.Number != number {
			err = fmt.Errorf("the answer is about number %d, and not %d", got.Number, number)
		}
		if err == nil || !strings.Contains(err.Error(), "busy") || time.Now().After(end) {
			return got, err
		}
	}
}

var mountReasons = map[string]fsapi.TransactionCode{
	"invalid": fsapi.InvalidInput, "unsupported_version": fsapi.UnsupportedVersion, "unsupported": fsapi.UnsupportedOperation,
	"not_found": fsapi.MissingObject, "exists": fsapi.DestinationExists, "not_empty": fsapi.DirectoryNotEmpty, "denied": fsapi.AccessDenied,
	"read_only": fsapi.ReadOnlyView, "changed": fsapi.RevisionConflict, "cycle_or_root": fsapi.CycleOrRoot, "placement": fsapi.PlacementConflict,
	"unavailable": fsapi.AuthorityUnavailable, "no_room": fsapi.ResourceLimit, "io": fsapi.TransactionIO, "number_taken": fsapi.IDConflict,
	"never_asked": fsapi.UnknownID, "cancelled": fsapi.AbortRequested,
}

// outcome asks and puts the answer into the words of the oracle. digest is that of the request, zero for a question about a number.
func (t *mountTarget) outcome(id fsapi.TransactionID, digest fsapi.Digest, replaced *fsapi.ObjectID, words ...string) fsapi.TransactionOutcome {
	out := fsapi.TransactionOutcome{ID: id, State: fsapi.Indeterminate, Uncertainty: fsapi.DecisionUnresolved}
	got, err := t.asks(t.base+id.Number, words...)
	if err != nil {
		t.breaks(fmt.Errorf("%v: %w", words, err))
		return out
	}
	code, known := mountReasons[got.Reason]
	switch {
	case got.State == admin.TransactionUnknown:
		return out
	case got.State == admin.TransactionRetired:
		return fsapi.TransactionOutcome{ID: id, State: fsapi.RetiredID}
	case got.State == admin.TransactionRefused && !got.Claimed && known:
		return fsapi.TransactionOutcome{ID: id, State: fsapi.Rejected, Code: code}
	}
	digest, err = t.claimed(id.Number, digest, code == fsapi.IDConflict)
	if err != nil {
		t.breaks(fmt.Errorf("%v: %+v: %w", words, got, err))
		return out
	}
	out = fsapi.TransactionOutcome{ID: id, Claimed: true, RequestDigest: digest}
	switch {
	case got.State == admin.TransactionRefused && known:
		out.State, out.Code = fsapi.Rejected, code
	case got.State == admin.TransactionPending:
		out.State, out.Stage = fsapi.Pending, fsapi.Preparing
	case got.State == admin.TransactionAborted && known:
		d := decisionOf(id)
		out.State, out.Code, out.AbortDecision = fsapi.Aborted, code, &d
	case got.State == admin.TransactionCommitted:
		result, err := t.committed(id, got.Object, replaced)
		if err != nil {
			t.breaks(err)
		}
		out.State, out.Result = fsapi.Committed, &result
	default:
		t.breaks(fmt.Errorf("%v: %+v", words, got))
	}
	return out
}

// claimed is the request that has the number: this one, unless the number is taken. Then the one that took it may still be on its way back.
func (t *mountTarget) claimed(number uint64, digest fsapi.Digest, taken bool) (fsapi.Digest, error) {
	for end := time.Now().Add(t.MountSuite.Budget); ; time.Sleep(10 * time.Millisecond) {
		t.mu.Lock()
		first, ok := t.claims[number]
		if !ok && !taken && digest != (fsapi.Digest{}) {
			t.claims[number], first, ok = digest, digest, true
		}
		t.mu.Unlock()
		if ok {
			return first, nil
		}
		if time.Now().After(end) {
			return first, errors.New("a claim that nobody here asked for")
		}
	}
}

// committed is the receipt: the object comes from the command, the rest from here.
func (t *mountTarget) committed(id fsapi.TransactionID, object string, replaced *fsapi.ObjectID) (fsapi.CommittedResult, error) {
	allocation, err := fsapi.ParseUUID(object)
	t.mu.Lock()
	defer t.mu.Unlock()
	moved, ok := t.objects[binary.BigEndian.Uint64(allocation[:8])^binary.BigEndian.Uint64(allocation[8:])] // as the export makes st_ino
	if err != nil || !ok {
		return fsapi.CommittedResult{}, errors.Join(fmt.Errorf("the command moved %q, which the mounts never showed", object), err)
	}
	r, again := t.results[id.Number]
	if !again {
		d := decisionOf(id)
		r = fsapi.CommittedResult{Object: moved, Replaced: replaced, Decision: d, Visibility: fsapi.Visibility{Closure: AnchorVolume, Manifest: 1, Generation: id.Number}}
		for _, v := range []fsapi.UUID{AnchorVolume, VolumeOne, VolumeTwo} {
			at := d.Record
			at.Volume = v
			r.Positions = append(r.Positions, at)
		}
		t.results[id.Number] = r
	}
	r.Object = moved
	return r, nil
}

func decisionOf(id fsapi.TransactionID) fsapi.DecisionRef {
	at := fsapi.Position{Volume: AnchorVolume, Generation: AnchorVolume, Configuration: AnchorVolume, Epoch: 1, Sequence: id.Number}
	return fsapi.DecisionRef{ID: fsapi.DecisionID{Coordinator: at.Volume, Generation: at.Generation, Configuration: at.Configuration, Epoch: 1, Term: 1, Request: id}, Record: at}
}

// Aliases is Target.
func (t *mountTarget) Aliases() AliasOps { return mountAliases{t} }

type mountAliases struct{ t *mountTarget }

func (a mountAliases) do(op FileOp, p VolumePath, cred fsapi.Cred) (FileAnswer, error) {
	at, who := mountFolders[p.Volume], a.t.user(cred)
	op.Mount, op.Path, op.UID, op.GID = at.mount, path.Join(suiteFolder, at.name, p.Path), who.UID, who.GID
	return a.t.Mounts.Do(op)
}

func (a mountAliases) Read(p VolumePath, c fsapi.Cred) ([]byte, error) {
	got, err := a.do(FileOp{Do: OpRead}, p, c)
	return got.Data, err
}

func (a mountAliases) Write(p VolumePath, data []byte, c fsapi.Cred) error {
	_, err := a.do(FileOp{Do: OpWrite, Data: data}, p, c)
	return err
}

func (a mountAliases) Chmod(p VolumePath, mode uint16, c fsapi.Cred) error {
	_, err := a.do(FileOp{Do: OpChmod, Mode: mode}, p, c)
	return err
}

func (a mountAliases) Unlink(p VolumePath, c fsapi.Cred) error {
	_, err := a.do(FileOp{Do: OpUnlink}, p, c)
	return err
}

func (a mountAliases) Open(p VolumePath, c fsapi.Cred) (Handle, error) {
	got, err := a.do(FileOp{Do: OpOpen}, p, c)
	return Handle(got.Handle), err
}

func (a mountAliases) ReadHandle(h Handle) ([]byte, error) {
	got, err := a.do(FileOp{Do: OpHeld, Handle: uint64(h)}, VolumePath{Volume: VolumeOne}, User)
	return got.Data, err
}

func (a mountAliases) Close(h Handle) error {
	_, err := a.do(FileOp{Do: OpClose, Handle: uint64(h)}, VolumePath{Volume: VolumeOne}, User)
	return err
}

var errNoLocks = fmt.Errorf("%w: the mounts are made with nolock, so no lock goes from one to the other", ErrSkip)

func (mountAliases) Lock(VolumePath, uint64) error   { return errNoLocks }
func (mountAliases) Unlock(VolumePath, uint64) error { return errNoLocks }

func (mountAliases) Map(VolumePath, fsapi.Cred) (Handle, error) {
	return 0, fmt.Errorf("%w: an NFS client shows a change of another one in a mapping only after a new open", ErrSkip)
}
