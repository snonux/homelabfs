package daemoncli

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"time"

	"golang.org/x/sys/unix"

	"git.buetow.org/homelabfs/internal/cluster"
	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/segment"
	"git.buetow.org/homelabfs/internal/recovery/tornwitness"
	"git.buetow.org/homelabfs/internal/vfs"
)

// journal-witness (docs/spec/Checkpoints-W3-daemon-retention.md, "A torn earlier journal") answers journal-repair-tail of
// another node: does anything on this node's disk name a frame of that node's journal at
// or past the cut one? It only reads, and it needs this node's replication stopped: what a
// running one holds in memory can still reach the disk.

// parseWitness returns the configuration file and the question.
func parseWitness(args []string, stderr io.Writer) (config string, q tornwitness.Question, err error) {
	f := flag.NewFlagSet("journal-witness", flag.ContinueOnError)
	f.SetOutput(stderr)
	f.StringVar(&config, "config", "", "this node's configuration file")
	validation := f.Bool("disposable-validation", false, "required: the volume holds disposable data only")
	stream := f.String("stream", "", "the journal, as journal-repair-tail prints it")
	f.Uint64Var(&q.Sequence, "sequence", 0, "the cut frame, as journal-repair-tail prints it")
	f.StringVar(&q.End, "end", "", "the length and hash of the cut end, as journal-repair-tail prints them")
	f.StringVar(&q.Starts, "origin-starts", "", "the starts of the journal's node, as journal-repair-tail prints them")
	if err := f.Parse(args); err != nil {
		return config, q, err
	}
	if config == "" || !*validation || *stream == "" || !q.Valid() || f.NArg() != 0 {
		return config, q, errors.New("journal-witness requires --config FILE --disposable-validation --stream NAME --sequence N --end END --origin-starts STARTS, as journal-repair-tail prints them")
	}
	q.Stream, err = tornwitness.ParseStream(*stream)
	return config, q, err
}

func runJournalWitness(ctx context.Context, args []string, output, stderr io.Writer) (retErr error) {
	config, q, err := parseWitness(args, stderr)
	if err != nil {
		return err
	}
	j, err := openStoppedJournal(ctx, config)
	if err != nil {
		return err
	}
	defer func() { retErr = errors.Join(retErr, j.close()) }()
	switch {
	case q.Stream.Cluster != j.cluster || q.Stream.Volume != j.volume:
		return errors.New("the journal is of another cluster or volume than this configuration")
	case q.Stream.Origin == j.node:
		return errors.New("the journal is of this node: run journal-repair-tail here, and journal-witness on every other node")
	}
	w := tornwitness.Witness{Node: j.node.String(), Question: q, Made: time.Now().UTC().Format(time.RFC3339)}
	if w.Starts, err = j.starts(); err != nil {
		return fmt.Errorf("no witness: %w", err)
	}
	if w.Disk, err = j.scan(ctx, q, nil); err != nil {
		return fmt.Errorf("no witness: %w", err)
	}
	raw, err := w.Encode()
	if err != nil {
		return err
	}
	_, err = output.Write(raw)
	return err
}

// stoppedJournal is the journal root of a node whose replication does not run, and
// cannot start before close.
type stoppedJournal struct {
	c                     Config
	configFile            string
	node, cluster, volume fsapi.UUID
	peers                 []fsapi.UUID // every other node that is known to be or to have been one
	listed                int          // so many of them, the first, are in the cluster file or the authority
	authority             bool         // one is installed
	lock                  *os.File
	root                  *vfs.OS
}

func openStoppedJournal(ctx context.Context, configFile string) (*stoppedJournal, error) {
	c, err := loadConfig(ctx, configFile)
	if err != nil {
		return nil, err
	}
	if !c.AllOrigin || !c.AllOriginRetention || c.AllOriginCluster == "" {
		return nil, errors.New("this is for a node with all_origin_retention, which is off by default: nothing else waits for an earlier journal")
	}
	if err := checkNode(c); err != nil {
		return nil, err
	}
	j := &stoppedJournal{c: c, configFile: configFile}
	if j.node, err = fsapi.ParseUUID(c.NodeID); err != nil {
		return nil, err
	}
	if j.volume, err = fsapi.ParseUUID(c.VolumeID); err != nil {
		return nil, err
	}
	if err := j.readPeers(ctx); err != nil {
		return nil, err
	}
	dir := filepath.Join(c.ControlDir, "normal-journal")
	j.lock, err = lockJournalDir(dir, unix.LOCK_EX)
	if errors.Is(err, unix.EWOULDBLOCK) {
		return nil, fmt.Errorf("replication runs on this node; stop it on every node of the volume first: %w", err)
	}
	if err != nil {
		return nil, err // also without a directory: no journal is no answer
	}
	if err := checkPath(dir, false); err != nil {
		return nil, errors.Join(err, j.lock.Close())
	}
	if err := cluster.CheckNotShut(c.ControlDir); err != nil { // again, behind the lock that a shut takes too
		return nil, errors.Join(err, j.lock.Close())
	}
	if j.root, err = vfs.NewOS(ctx, dir); err != nil {
		return nil, errors.Join(err, j.lock.Close())
	}
	return j, nil
}

func (j *stoppedJournal) close() error { return errors.Join(j.root.Close(), j.lock.Close()) }

// scan reads the journal root, and what else of the control directory can hold a record.
func (j *stoppedJournal) scan(ctx context.Context, q tornwitness.Question, own *segment.OwnCutEnd) (tornwitness.Result, error) {
	extra, err := j.controlRecords(ctx)
	if err != nil {
		return tornwitness.Result{}, err
	}
	// A journal shorter than its note of the last clean stop: the trace is made here, and the scan finds it.
	if err := checkEnds(ctx, j.c.ControlDir, j.root); err != nil && !errors.Is(err, errShorter) {
		return tornwitness.Result{}, err
	}
	r, err := tornwitness.Scan(ctx, j.root, q, own, extra...)
	if err == nil {
		err = j.checkBirth(&r)
	}
	return r, err
}

// maxRecordBook bounds what is read of a file beside the journal root.
const maxRecordBook = 1 << 30

// readRegular reads a whole regular file of at most limit bytes, without following a link.
func readRegular(name string, limit int64) (_ []byte, retErr error) {
	fd, err := unix.Open(name, unix.O_RDONLY|unix.O_NOFOLLOW|unix.O_NONBLOCK|unix.O_CLOEXEC, 0)
	if err != nil {
		return nil, &fs.PathError{Op: "open", Path: name, Err: err}
	}
	f := os.NewFile(uintptr(fd), name)
	defer func() { retErr = errors.Join(retErr, f.Close()) }()
	st, err := f.Stat()
	if err != nil {
		return nil, err
	}
	if !st.Mode().IsRegular() || st.Size() > limit {
		return nil, fmt.Errorf("%s is no regular file of at most %d bytes", name, limit)
	}
	raw, err := io.ReadAll(io.LimitReader(f, limit+1))
	if err == nil && int64(len(raw)) > limit {
		err = fmt.Errorf("%s has more than %d bytes", name, limit)
	}
	return raw, err
}
