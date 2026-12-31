package daemoncli

import (
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"maps"
	"path/filepath"
	"slices"
	"strings"

	"git.buetow.org/homelabfs/internal/cluster"
	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/journal/segment"
	"git.buetow.org/homelabfs/internal/normalnode"
	"git.buetow.org/homelabfs/internal/recovery/tornwitness"
)

// journal-repair-tail (docs/spec/Checkpoints-W3-daemon-retention.md, "A torn earlier journal") sets aside the half frame, or
// half seal, with which an earlier daemon of this node ended its own replication journal.
// Without it such a journal stops every trim for good. Like volume-repair-tail it is
// offline and only says what it would do until it gets --confirm. Unlike there, other nodes
// can have been told of the frame, so each of them has to answer first (journal-witness).

// journalStake is what no check can rule out.
const journalStake = `No file on any node names this frame. That does not show what was only in memory.
Check first:
  - replication was stopped on every node before the first witness was made, and
    has not run on any of them since. A start of this node shows, one of another
    node does not: compare the times and starts above;
  - no node's disk was set back in time or copied: no journal was set back to
    a snapshot (zfs rollback), alone or together with its control directory,
    none is a clone or a copy made with zfs send, no pool was rewound at its
    import, no virtual machine's disk was set back or copied by its host, and
    no node was set up again under its old name. Such a disk knows of nothing,
    and its witness looks clean: look at the snapshots and the history of every
    pool, and of the host below it;
  - the datasets do not have sync=disabled, and zpool status shows no errors;
  - every layer below keeps a flush (bhyve virtual disks: not verified);
  - a kill, a power cut or a full dataset explains the half frame;
  - a write that was saved on one disk and otherwise only in the memory of
    another node can be this frame, also after a normal stop (case 5). Compare
    its operation with your clients.

OPEN, and why this command is for disposable data only (REVIEW-cl5-6.md). The plan
is made because no disk has a record of a loss and every disk has the birth
record of its node. It throws a write that was confirmed as safe out of this
journal for good, and no check here sees it, in the cases below. What that looks
like: A file that a program was told is saved can be missing or old afterwards.
All nodes agree on it, and no message says so. The cases:
  1. a node's disk lost data and nothing was written down: its program did not
     notice, or the power went or the disk was full before the record was safe,
     or the disk later lost that record too. Or the disk, or the host below
     it, reported data as written that it had only in a buffer. This is not
     checked for the lab's virtual disks.
  2. a node's program noticed damage, and it was gone again before a record was
     made: a file could not be read once and could be read a moment later; or
     a part of the program saw it that writes no record (a takeover, a start
     that installs no authority, this command and journal-witness); or the
     record could not be written;
  3. a node's disk was set back in time or is a copy, by any means that keeps
     file numbers and times: a snapshot, a clone, zfs send, a pool rewound at
     its import, or the disk of a virtual machine set back or copied by its
     host. Its journal and control directory together, from any time. Or its
     journal alone, from after the node's last start. After a clean stop the
     node or this command notices that its journal alone was set back. It
     does not if the node was killed, crashed, lost power or ended with an
     error before, or if the stop could not write its note (a full disk; that
     is only in the node's log).
     Often another node's copies show it; not always;
  4. a node was set up again under its old name, with a new control directory
     and a new journal;
  5. A write was saved on one disk and otherwise only in the memory of another
     node. That memory is gone whenever that node's program ends, also at a
     normal stop, which this repair asks for first. If the one disk did not
     keep the write, it can be the one that is thrown out.
  6. Somebody removed, moved or changed files in the journal or in the control
     directory by hand, above all replica-lost-v3 and journal-ends-v1.
On FreeBSD's ZFS only this was tried, in test VMs: power cuts on a disk that
keeps every flush, and a journal alone that was rolled back, cloned, sent or
copied. The other cases were not, and nothing was tried on the disks of this
node.
Look at every node by hand before you confirm: its log, its mounts, its status.
`

// ErrJournalRefused marks a cut end that stays where it is.
var ErrJournalRefused = errors.New("the journal is not repaired, and nothing was changed")

type repairJournalFlags struct {
	config, journal, confirm string
	witnesses                []string
	markLost, gone           string // an own journal that is short (repair_journal_mark.go)
	noWitness                bool   // the operator's word that the mark may end this node's word for good
	endsAt                   uint64
}

func parseRepairJournal(args []string, stderr io.Writer) (v repairJournalFlags, err error) {
	f := flag.NewFlagSet("journal-repair-tail", flag.ContinueOnError)
	f.SetOutput(stderr)
	f.StringVar(&v.config, "config", "", "this node's configuration file")
	validation := f.Bool("disposable-validation", false, "required: the volume holds disposable data only")
	f.StringVar(&v.journal, "journal", "", "the journal's UUID, if more than one ends in half a frame")
	f.StringVar(&v.confirm, "confirm", "", "the digest of the plan that a run without this flag printed")
	f.Func("witness", "the output of journal-witness on another node; once for each of them", func(name string) error {
		v.witnesses = append(v.witnesses, name)
		return nil
	})
	f.StringVar(&v.markLost, "mark-lost", "", "the UUID of an own journal of this node that lost its last frames; with --ends-at, and nothing else")
	f.Uint64Var(&v.endsAt, "ends-at", 0, "the last whole frame that the journal of --mark-lost still has; 0 with --stream if it is gone whole")
	f.BoolVar(&v.noWitness, "no-longer-a-witness", false, "with --mark-lost: make the mark, which takes this node out of every repair for good; without it the command only says what it would do")
	f.StringVar(&v.gone, "stream", "", "with --mark-lost and --ends-at 0: the name of a journal that is gone whole, as the refusal prints it")
	if err := f.Parse(args); err != nil {
		return v, err
	}
	if v.config == "" || !*validation || f.NArg() != 0 {
		return v, errors.New("journal-repair-tail requires --config FILE --disposable-validation, and takes --journal UUID, --witness FILE and --confirm DIGEST, or --mark-lost UUID --ends-at N")
	}
	endsAt := false
	f.Visit(func(given *flag.Flag) { endsAt = endsAt || given.Name == "ends-at" })
	if (v.markLost != "") != endsAt || v.markLost != "" && (v.journal != "" || v.confirm != "" || len(v.witnesses) > 0) {
		return v, errors.New("--mark-lost UUID and --ends-at N go together, and with no other flag of the repair")
	}
	if v.noWitness && v.markLost == "" {
		return v, errors.New("--no-longer-a-witness and --mark-lost go together")
	}
	// --stream may be given with any end, so that one printed command holds for every journal (REVIEW-cl5.md, M3).
	if v.gone != "" && v.markLost == "" || v.gone == "" && endsAt && v.endsAt == 0 {
		return v, errors.New("--stream NAME goes with --mark-lost, and --ends-at 0 needs it: they mark a journal of which no whole frame is left")
	}
	return v, nil
}

func runRepairJournal(ctx context.Context, args []string, output, stderr io.Writer) (retErr error) {
	v, err := parseRepairJournal(args, stderr)
	if err != nil {
		return err
	}
	j, err := openStoppedJournal(ctx, v.config)
	if err != nil {
		return err
	}
	defer func() { retErr = errors.Join(retErr, j.close()) }()
	if v.markLost != "" {
		return j.markLost(ctx, v, output)
	}
	end, err := j.cutJournal(ctx, v.journal)
	if err != nil {
		return err
	}
	if end == nil {
		if v.confirm != "" { // an earlier run can have died before its last sync
			if err := j.syncAll(ctx); err != nil {
				return err
			}
		}
		_, err = fmt.Fprintln(output, "no journal of this node ends in half a frame or seal. Nothing was changed.\nStart replication as usual.")
		return err
	}
	plan, err := j.plan(ctx, end, v.witnesses, output)
	if err != nil {
		return err
	}
	if v.confirm == "" {
		return plan.print(output, j, v)
	}
	if plan.Digest != v.confirm {
		return fmt.Errorf("%w: the plan has digest %s now, and %s was confirmed", ErrJournalRefused, plan.Digest, v.confirm)
	}
	return j.setAside(ctx, plan, end, output)
}

// readPeers takes every other node of the cluster file, whatever its admission, and of
// the installed authority: each can have a copy of this node's journals.
func (j *stoppedJournal) readPeers(ctx context.Context) error {
	registry, err := cluster.JSONFile{Path: j.c.AllOriginCluster}.Load(ctx)
	if err != nil {
		return err
	}
	j.cluster = registry.Cluster
	var ids []fsapi.UUID
	for _, n := range registry.Nodes {
		ids = append(ids, n.ID)
	}
	// Without a file there is no error: a new authority may be on its way, and the old one,
	// which knew nodes that are gone, was moved away. The operator is told.
	if j.c.AllOriginAuthority != "" {
		a, ok, err := normalnode.LoadAuthorityFile(j.c.AllOriginAuthority)
		if err != nil {
			return err
		}
		ids, j.authority = append(ids, a.Admitted...), ok
	}
	j.addPeers(ids)
	j.listed = len(j.peers)
	if len(j.peers) == 0 {
		return errors.New("the cluster file names no other node, so nobody can say what was sent")
	}
	return nil
}

func (j *stoppedJournal) addPeers(ids []fsapi.UUID) {
	for _, id := range ids {
		if id != j.node && !slices.Contains(j.peers, id) {
			j.peers = append(j.peers, id)
		}
	}
}

// addSeen adds the nodes that a disk knows as nodes of the volume: a node that was replaced
// in the cluster file had it too, and can have been told of the frame.
func (j *stoppedJournal) addSeen(r tornwitness.Result) error {
	ids := make([]fsapi.UUID, 0, len(r.Nodes)+len(r.Confirmed))
	for _, text := range slices.Concat(r.Nodes, slices.Sorted(maps.Keys(r.Confirmed))) {
		id, err := fsapi.ParseUUID(text)
		if err != nil {
			return fmt.Errorf("%w: node %q: %w", ErrJournalRefused, text, err)
		}
		ids = append(ids, id)
	}
	j.addPeers(ids)
	return nil
}

// cutJournal finds the one journal of this node that ends in half a frame or seal: the
// one with the UUID want, if that is given. Nil without an error: there is none. Another
// damage is named and never repaired.
func (j *stoppedJournal) cutJournal(ctx context.Context, want string) (*segment.OwnCutEnd, error) {
	streams, err := segment.OriginStreams(ctx, j.root, j.cluster, j.volume, j.node)
	if err != nil {
		return nil, err
	}
	return j.cutOf(ctx, streams, want)
}

// zerosStay is said with every journal that is damaged in another way than by a cut end
// (docs/spec/Checkpoints-W3-daemon-retention.md, Limits; r15-4d4, Z1).
const zerosStay = "A journal that ends in zeros after a power cut is among these and stays refused: the rule to take such an end is not built, as ZFS writes a file's new length and its bytes in one transaction, so a power cut leaves no zeros there. Zeros mean that the pool did not keep its word; keep the disk as it is"

// cutOf is cutJournal over streams.
func (j *stoppedJournal) cutOf(ctx context.Context, streams []record.OriginStream, want string) (*segment.OwnCutEnd, error) {
	var cut []*segment.OwnCutEnd
	var names []string
	var damaged []error
	known := false
	for _, s := range streams {
		if want != "" && s.Journal.String() != want {
			continue
		}
		known = true
		end, err := segment.FindOwnCutEnd(ctx, j.root, s, segment.OriginLimits{})
		if err != nil {
			damaged = append(damaged, fmt.Errorf("journal %s: %w", s.Journal, err))
		} else if end != nil {
			cut, names = append(cut, end), append(names, s.Journal.String())
		}
	}
	switch {
	case want != "" && !known:
		return nil, fmt.Errorf("this node has no journal %s", want)
	case len(damaged) > 0:
		return nil, fmt.Errorf("%w. This is more than a cut end, and no command repairs it. %s: %w", ErrJournalRefused, zerosStay, errors.Join(damaged...))
	case len(cut) > 1:
		return nil, fmt.Errorf("%w: %d journals end in half a frame or seal; repair them one after the other with --journal: %s", ErrJournalRefused, len(cut), strings.Join(names, " "))
	case len(cut) == 0:
		return nil, nil
	}
	return cut[0], nil
}

func (j *stoppedJournal) syncAll(ctx context.Context) error {
	streams, err := segment.OriginStreams(ctx, j.root, j.cluster, j.volume, j.node)
	for _, s := range streams {
		err = errors.Join(err, segment.SyncOwnCutEnd(ctx, j.root, s))
	}
	return err
}

// journalPlan is what is printed, confirmed and kept beside the evidence.
type journalPlan struct {
	Format    string                `json:"format"`
	Node      string                `json:"node"`
	Question  tornwitness.Question  `json:"question"`
	File      string                `json:"file"`
	Seal      bool                  `json:"seal"`
	Length    uint64                `json:"length"`
	SHA256    string                `json:"sha256"`
	Shown     string                `json:"shown"`
	LastWhole uint64                `json:"last_whole_sequence"`
	LastSum   string                `json:"last_whole_sha256"`
	Evidence  string                `json:"evidence"`
	Own       tornwitness.Result    `json:"own_disk"`
	Witnesses []tornwitness.Witness `json:"witnesses"`
	Authority bool                  `json:"authority_installed"`
	Digest    string                `json:"plan_digest,omitempty"`
}

// plan makes the plan, or says who names the frame or has not answered.
func (j *stoppedJournal) plan(ctx context.Context, end *segment.OwnCutEnd, files []string, output io.Writer) (journalPlan, error) {
	starts, err := j.starts()
	if err != nil {
		return journalPlan{}, fmt.Errorf("%w: %w", ErrJournalRefused, err)
	}
	q := tornwitness.Question{Stream: end.Stream, Sequence: end.Sequence, End: tornwitness.EndText(end.Length, end.SHA256), Starts: starts}
	p := journalPlan{Format: "homelabfs.journal-repair-tail/2", Authority: j.authority, Node: j.node.String(), Question: q, File: segment.OriginDirectory(end.Stream) + "/" + end.Name,
		Seal: end.Seal, Length: end.Length, SHA256: hex.EncodeToString(end.SHA256[:]), Shown: shownBy(end), Evidence: end.Path}
	if end.Last != nil {
		p.LastWhole, p.LastSum = end.Last.Sequence, hex.EncodeToString(end.Last.SHA256[:])
	}
	if p.Own, err = j.scan(ctx, q, end); err != nil {
		return p, fmt.Errorf("%w: %w", ErrJournalRefused, err)
	}
	if err := j.addSeen(p.Own); err != nil {
		return p, err
	}
	if p.Witnesses, err = j.readWitnesses(q, files); err != nil {
		return p, err
	}
	missing := j.missing(p.Witnesses)
	if err := errors.Join(p.emergency(), p.named(), p.lost()); err != nil {
		if len(missing) > 0 { // the others are asked all the same: one may have the frame (Q7)
			err = errors.Join(err, j.askWitnesses(output, p, missing, true))
		}
		return p, err
	}
	if len(missing) > 0 {
		if err := j.askWitnesses(output, p, missing, false); err != nil {
			return p, err
		}
		return p, fmt.Errorf("%w: a witness of %d other nodes is missing", ErrJournalRefused, len(missing))
	}
	raw, err := json.Marshal(p)
	sum := sha256.Sum256(raw)
	p.Digest = hex.EncodeToString(sum[:])
	return p, err
}

// readWitnesses takes at most one answer of each other node, to this question. The order
// is that of the nodes, so that the digest does not depend on the command line.
func (j *stoppedJournal) readWitnesses(q tornwitness.Question, files []string) ([]tornwitness.Witness, error) {
	out := []tornwitness.Witness{}
	for _, name := range files {
		raw, err := readRegular(name, tornwitness.MaxWitness)
		if err != nil {
			return nil, err
		}
		w, err := tornwitness.DecodeWitness(raw)
		switch {
		case err != nil:
			return nil, fmt.Errorf("%w: %s: %w", ErrJournalRefused, name, err)
		case w.Question != q && w.Question.Stream == q.Stream && w.Question.Sequence == q.Sequence:
			return nil, fmt.Errorf("%w: %s is out of date: the cut end of the journal is another one now, or this node has started since. Ask every node again", ErrJournalRefused, name)
		case w.Question != q:
			return nil, fmt.Errorf("%w: %s answers for frame %d of journal %s, not for frame %d of %s", ErrJournalRefused, name, w.Question.Sequence, w.Question.Stream.Journal, q.Sequence, q.Stream.Journal)
		case slices.ContainsFunc(out, func(x tornwitness.Witness) bool { return x.Node == w.Node }):
			return nil, fmt.Errorf("%w: two witnesses of node %s", ErrJournalRefused, w.Node)
		}
		if err := j.addSeen(w.Disk); err != nil {
			return nil, err
		}
		out = append(out, w)
	}
	for _, w := range out { // after all of them: one can know a node that another is of
		if !slices.ContainsFunc(j.peers, func(id fsapi.UUID) bool { return id.String() == w.Node }) {
			return nil, fmt.Errorf("%w: a witness is of node %s, which is no other node of this cluster", ErrJournalRefused, w.Node)
		}
	}
	slices.SortFunc(out, func(x, y tornwitness.Witness) int { return strings.Compare(x.Node, y.Node) })
	return out, nil
}

func (j *stoppedJournal) missing(have []tornwitness.Witness) (out []fsapi.UUID) {
	for _, id := range j.peers {
		if !slices.ContainsFunc(have, func(w tornwitness.Witness) bool { return w.Node == id.String() }) {
			out = append(out, id)
		}
	}
	return out
}

// named refuses if anything names the frame, with everything that does.
func (p journalPlan) named() error {
	var all []error
	add := func(node string, r tornwitness.Result) {
		for _, f := range r.Found {
			all = append(all, fmt.Errorf("node %s: %s: %s", node, f.File, f.What))
		}
		if r.More > 0 {
			all = append(all, fmt.Errorf("node %s: and %d more", node, r.More))
		}
	}
	add(p.Node, p.Own)
	for _, w := range p.Witnesses {
		add(w.Node, w.Disk)
	}
	if len(all) == 0 {
		return nil
	}
	return fmt.Errorf("%w: frame %d of journal %s, or a later one, is named. Somebody was told of it, so it can be acknowledged data that this disk lost. Keep every disk as it is:\n%w",
		ErrJournalRefused, p.Question.Sequence, p.Question.Stream.Journal, errors.Join(all...))
}

// lost refuses if a node has less of the journal than some disk shows it to have confirmed:
// its disk was emptied, replaced or set back, and then its witness knows nothing. A copy
// that was trimmed has the confirmed frames behind it (Held counts them). The same goes for
// a journal of the node itself, of which another disk has more than the node, and for the origin
// too: what it lost can be the rest of the cut frame. A loss
// in any other journal of a disk counts as well (faulty).
func (p journalPlan) lost() error {
	short, _ := p.shorter(p.Node, p.Own)
	all := append(append(traced(p.Node, p.Own), faulty(p.Node, p.Own)...), short...)
	for _, w := range p.Witnesses {
		all = append(all, faulty(w.Node, w.Disk)...)
		var confirmed uint64
		for _, r := range append([]tornwitness.Result{p.Own}, results(p.Witnesses)...) {
			confirmed = max(confirmed, r.Confirmed[w.Node])
		}
		if confirmed > w.Disk.Held {
			all = append(all, fmt.Errorf("node %s has the journal up to frame %d, and confirmed it up to frame %d", w.Node, w.Disk.Held, confirmed))
		}
		short, _ := p.shorter(w.Node, w.Disk)
		all = append(append(all, short...), traced(w.Node, w.Disk)...)
	}
	if len(all) == 0 {
		return nil
	}
	return fmt.Errorf("%w: a disk lost data, so its witness cannot say what it was told. Keep every disk as it is:\n%w", ErrJournalRefused, errors.Join(all...))
}

// traced refuses a disk, the origin's or a witness's, that has the trace of a loss, a doubt
// or a mark (docs/spec/Checkpoints-W3-noted-disks.md; REVIEW-cl5.md, K1, L1 to P3). The
// repair cuts only with the full proof that no node secured the frame, and such a disk
// cannot say what it once had: a loss can have taken a whole copy with its directory. What it
// holds now, and whether a journal began after the loss, is not asked.
func traced(node string, r tornwitness.Result) []error {
	why := r.Unproved()
	if why == "" {
		return unborn(node, r)
	}
	return []error{fmt.Errorf("node %s once noted a loss, a doubt or a mark: %s. Such a disk cannot say what it once had, so it is in no repair, of its own journals or as a witness for another node's. What to do: nothing to this journal, the cut end stays as it is. There is no way out by a flag, and a way to make that node count again (a new data directory for it) is not built. Never move %s away by hand: that makes a false witness", node, why, tornwitness.LossTree)}
}

// unborn refuses a disk, the origin's or a witness's, without a birth record that counts
// (birth.go). The trace is a sign that a healthy disk lacks, and so does a disk that was
// emptied, replaced or not mounted; the record is the sign that only this node's journal has.
func unborn(node string, r tornwitness.Result) []error {
	why := r.NotBorn()
	if why == "" {
		return nil
	}
	return []error{fmt.Errorf("node %s cannot show that its disk is the journal that this node began and always ran on: %s. Such a disk cannot say what the node once had, so it is in no repair, of its own journals or as a witness for another node's. Every disk that was begun before this version is one. %s", node, why, tornwitness.BirthAdvice)}
}

// faulty says what shows that node's disk r lost frames that it had synced, of whichever
// journal. The same fault can have taken the frame in question: on another node the copy of it,
// which no checkpoint named yet, and on the origin the rest of the cut frame itself. It is
// refused for good once it was noted, since frames that came back hide the loss.
func faulty(node string, r tornwitness.Result) (all []error) {
	if r.Lost != "" {
		all = append(all, fmt.Errorf("node %s once lost frames that it had confirmed, also if it has them again (%s)", node, r.Lost))
	}
	for _, c := range r.Short {
		if stream, err := tornwitness.ParseStream(c.Journal); err == nil && stream.Origin.String() == node && isMarked(r, c.Journal, c.Held) {
			continue // shorter decides on it
		}
		all = append(all, fmt.Errorf("node %s has journal %s up to frame %d, and confirmed it up to frame %d", node, c.Journal, c.Held, c.Confirmed))
	}
	return all
}

// emergency refuses every disk on which an emergency tool left a resynced copy or whole frames
// set aside, of whatever journal (docs/spec/Checkpoints-W3-daemon-retention.md, "What the
// emergency tools leave"): a resynced copy never had the frames before its anchor, and frames
// set aside were synced and perhaps sent under numbers that the origin used again.
func (p journalPlan) emergency() error {
	var all []error
	for _, w := range append([]tornwitness.Witness{{Node: p.Node, Disk: p.Own}}, p.Witnesses...) {
		for _, e := range w.Disk.Emergency {
			all = append(all, fmt.Errorf("node %s, journal %s: %s (%s)", w.Node, e.Journal, e.Kind, e.Path))
		}
	}
	if len(all) == 0 {
		return nil
	}
	return fmt.Errorf("%w: a disk has what an emergency tool left, and this command cannot judge what such a disk was told or has told. It moves nothing, now or later; keep every disk as it is:\n%w", ErrJournalRefused, errors.Join(all...))
}

// shorter names each journal of node of which another disk has more than its own disk. A copy
// is made of frames alone that their origin had synced (delivery reads them from its journal),
// so that disk lost data. Nobody gives an origin such a frame back, so the journal stays short;
// an operator can mark it (repair_journal_mark.go), and it is not named again here while it still
// ends where its mark says: the mark is a trace, and traced refuses that disk for every journal
// (REVIEW-cl5-6.md, Q5). marked: at least one was not named for that reason.
func (p journalPlan) shorter(node string, disk tornwitness.Result) (all []error, marked bool) {
	most := map[string]uint64{}
	for _, r := range append([]tornwitness.Result{p.Own}, results(p.Witnesses)...) {
		for journal, n := range r.Journals {
			most[journal] = max(most[journal], n)
		}
	}
	for _, journal := range slices.Sorted(maps.Keys(most)) {
		stream, err := tornwitness.ParseStream(journal)
		has := disk.Journals[journal]
		mark, isMarked := disk.Marked[journal]
		switch {
		case err != nil:
			all = append(all, err)
		case stream.Origin.String() != node:
		case isMarked && has < mark.EndsAt:
			all = append(all, fmt.Errorf("node %s has its own journal %s up to frame %d, and it ended at frame %d when it was marked (%s): it lost more since.%s", node, stream.Journal, has, mark.EndsAt, mark.Made, wayOut(stream, has)))
		case isMarked: // also with more frames than at the mark: somebody put them back, and the mark stands (K5)
			marked = true
		case most[journal] > has:
			all = append(all, fmt.Errorf("node %s has its own journal %s up to frame %d, and another disk has it up to frame %d.%s", node, stream.Journal, has, most[journal], wayOut(stream, has)))
		}
	}
	return all, marked
}

// isMarked reports whether r has a mark for journal, which has not lost more since.
func isMarked(r tornwitness.Result, journal string, held uint64) bool {
	mark, ok := r.Marked[journal]
	return ok && mark.EndsAt <= held
}

// wayOut is what an operator can do about an own journal that is short.
func wayOut(stream record.OriginStream, has uint64) string {
	gone := ""
	if has == 0 {
		gone = " --stream " + tornwitness.StreamText(stream)
	}
	return fmt.Sprintf(" No node sends it back, and there is no way out: that node is in no repair any more, of its own journals or as a witness. To record it, on that node:\n  homelabfs journal-repair-tail --config FILE --disposable-validation --mark-lost %s --ends-at %d%s\n  It asks first, and it opens no repair", stream.Journal, has, gone)
}

func results(witnesses []tornwitness.Witness) (out []tornwitness.Result) {
	for _, w := range witnesses {
		out = append(out, w.Disk)
	}
	return out
}

// kindShown names a record kind, and says of the few kinds that no client's write is in
// them. Of every other one it says that a write can depend on it.
func kindShown(kind uint16) string {
	about := "a client's write can depend on it"
	switch kind {
	case record.NormalOpen, record.NormalSeal:
		about = "bookkeeping of the journal; no client's write is in it"
	case record.NormalFrontierKind:
		about = "a checkpoint of what this node holds; no client's write is in it"
	case record.NormalSourceReleaseKind:
		about = "the release of a trim; no client's write is in it"
	case record.NormalCloseKind, record.NormalForwardedReportKind:
		about = "a part of a report for a takeover; no client's write is in it"
	case record.NormalRecoveryKind:
		about = "what a takeover chose; no client's write is in it"
	case record.NormalLossRecoveryKind:
		about = "what a rollback left out; no client's write is in it"
	case record.NormalTransitionManifestKind:
		about = "what a takeover installs; no client's write is in it"
	}
	return fmt.Sprintf("record kind %d, %s: %s", kind, record.NormalKindName(kind), about)
}

// shownBy is what the cut bytes still say about the write. Their header has no checksum
// of its own, so this is a hint; the stream and the sequence in it were checked.
func shownBy(end *segment.OwnCutEnd) string {
	const kindAt, operationAt, creatorAt = 12, 24 + 6*16 + 8 + 8, 24 + 6*16 + 8 + 8 + 16
	b := end.Bytes
	switch {
	case end.Seal:
		return "the beginning of a seal, which holds no write; its frames are all whole"
	case len(b) < kindAt+2:
		return "too short to show what was written"
	case len(b) < creatorAt+32:
		return kindShown(binary.BigEndian.Uint16(b[kindAt:])) + "\n           too short to show the operation"
	}
	var operation, incarnation record.UUID
	copy(operation[:], b[operationAt:])
	copy(incarnation[:], b[creatorAt+16:])
	return fmt.Sprintf("%s\n           operation %s, daemon incarnation %s", kindShown(binary.BigEndian.Uint16(b[kindAt:])), operation, incarnation)
}

func (p journalPlan) head() string {
	what := fmt.Sprintf("frame %d", p.Question.Sequence)
	if p.Seal {
		what = fmt.Sprintf("a seal, before frame %d", p.Question.Sequence)
	}
	authority := "installed"
	if !p.Authority {
		authority = "NONE is installed here. A node that only an earlier one named, and that\n           has no journal on any of the disks, is not known and not asked"
	}
	return fmt.Sprintf(`DRY RUN: nothing was changed.
node:      %s, %s starts
authority: %s
journal:   %s
cut end:   %s, %d bytes, sha256 %s
           %s
last kept: frame %d, sha256 %s
`, p.Node, countOf(p.Question.Starts), authority, tornwitness.StreamText(p.Question.Stream), what, p.Length, p.SHA256, p.Shown, p.LastWhole, p.LastSum)
}

// countOf is the number in a tornwitness.StartsText.
func countOf(starts string) string {
	count, _, _ := strings.Cut(starts, "-")
	return count
}

// askRefused is askWitnesses for a plan that is refused whatever the others say (REVIEW-cl5-6.md,
// Q7): one of them may still have the frame whole, and only its answer shows that.
const askRefused = `This journal is not repaired, whatever the other nodes say: the reason is below.
One of them may still have this frame whole, and only its answer shows that. To
find it, stop replication on all nodes, run this on each of the nodes below, and
read "found" in the file that it writes:`

const askForPlan = `Nothing on this node's disk names it. Every other node has to answer too. Stop
replication on all nodes, and leave it stopped until the repair is done. Then run
this on each of the nodes below, and bring the file that it writes here:`

func (j *stoppedJournal) askWitnesses(output io.Writer, p journalPlan, missing []fsapi.UUID, refused bool) error {
	intro, then := askForPlan, "\nThen run this command again with --witness WITNESS for each file."
	if refused {
		intro, then = askRefused, "\nThe journal stays as it is; a frame that another node has is not lost."
	}
	_, err := fmt.Fprintf(output, `%s
%s

  homelabfs journal-witness --config FILE --disposable-validation --stream %s --sequence %d --end %s --origin-starts %s > WITNESS

`, p.head(), intro, tornwitness.StreamText(p.Question.Stream), p.Question.Sequence, p.Question.End, p.Question.Starts)
	for _, id := range missing {
		note := ""
		if slices.Index(j.peers, id) >= j.listed {
			note = ", which only a disk still knows. If it is gone for good, the journal stays as it is"
		}
		if err == nil {
			_, err = fmt.Fprintf(output, "  missing: node %s%s\n", id, note)
		}
	}
	if err == nil {
		_, err = fmt.Fprintln(output, then)
	}
	return err
}

func (p journalPlan) print(output io.Writer, j *stoppedJournal, v repairJournalFlags) error {
	var b strings.Builder
	b.WriteString(p.head())
	fmt.Fprintf(&b, "evidence:  the bytes are moved unchanged to\n           %s\n           with this plan in a .json file beside them\n", filepath.Join(j.root.HostPath(), p.Evidence))
	line := func(node string, r tornwitness.Result) {
		fmt.Fprintf(&b, "read:      node %s: %d frames in %d files; it has the journal up to frame %d\n", node, r.Frames, r.Files, r.Held)
		for _, c := range r.Cut {
			fmt.Fprintf(&b, "           on it, journal %s ends in a cut frame %d: %s\n", c.Journal, c.Sequence, c.Kind)
		}
		for _, journal := range slices.Sorted(maps.Keys(r.Marked)) {
			fmt.Fprintf(&b, "           its own journal %s lost frames and was marked %s at frame %d; a marked disk is in no repair\n", journal, r.Marked[journal].Made, r.Marked[journal].EndsAt)
		}
	}
	line(p.Node, p.Own)
	for _, w := range p.Witnesses {
		line(w.Node, w.Disk)
		fmt.Fprintf(&b, "           asked %s, after %s starts\n", w.Made, countOf(w.Starts))
	}
	fmt.Fprintf(&b, "plan:      %s\n\n%s\nTo set it aside:\n  homelabfs journal-repair-tail --config %s --disposable-validation", p.Digest, journalStake, v.config)
	if v.journal != "" {
		fmt.Fprintf(&b, " --journal %s", v.journal)
	}
	for _, name := range v.witnesses {
		fmt.Fprintf(&b, " --witness %s", name)
	}
	fmt.Fprintf(&b, " --confirm %s\n", p.Digest)
	_, err := io.WriteString(output, b.String())
	return err
}

// setAside carries the plan out. The note has the digest in its name: another plan for the
// same bytes, after a power cut brought them back, writes its own.
func (j *stoppedJournal) setAside(ctx context.Context, p journalPlan, end *segment.OwnCutEnd, output io.Writer) error {
	note, err := json.MarshalIndent(p, "", " ")
	if err != nil {
		return err
	}
	name := strings.TrimSuffix(p.Evidence, "partial") + p.Digest[:16] + ".json"
	if err := segment.SetOwnCutEndAside(ctx, j.root, segment.OriginLimits{}, *end, name, append(note, '\n')); err != nil {
		return fmt.Errorf("NOT done: %w. Run the command without --confirm again: it shows where the journal stands", err)
	}
	_, err = fmt.Fprintf(output, "done: journal %s ends with frame %d, and that is durable.\nThe %d bytes behind it are kept in\n  %s\nStart replication as usual; the start checks the journal again.\n",
		p.Question.Stream.Journal, p.LastWhole, p.Length, filepath.Join(j.root.HostPath(), p.Evidence))
	return err
}
