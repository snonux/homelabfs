package daemoncli

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"flag"
	"fmt"
	"hash/crc32"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/fsservice"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/vfs"
)

// Task 6m5: a start reads the journal fewer times than it did, and must refuse all that it refused.
// TestDamagedJournals starts a volume over each damaged journal in some ways and compares what the
// start says, what it logs and what it leaves on the disk with testdata/damaged-journals.golden. That
// file was written by the code before the change, which read the journal eleven times (commit
// 69310e7a plus this test), and no later commit may write it anew because a reading was merged.
var updateDamaged = flag.Bool("update-damaged-journals", false, "write testdata/damaged-journals.golden from this code")

// journalFiles is the journal of a stopped volume: two closed segments at least, and the open one.
type journalFiles struct {
	t      *testing.T
	dir    string
	closed []string
	open   string
}

func journalOf(t *testing.T, c Config) journalFiles {
	t.Helper()
	j := journalFiles{t: t}
	err := filepath.WalkDir(sourcePath(c), func(name string, d fs.DirEntry, err error) error {
		switch {
		case err != nil || d.IsDir():
			return err
		case strings.HasSuffix(name, "-open.hfj"):
			j.open = name
		case strings.HasSuffix(name, ".hfj"):
			j.closed = append(j.closed, name)
		}
		j.dir = filepath.Dir(name)
		return nil
	})
	if err != nil || len(j.closed) < 2 || j.open == "" {
		t.Fatalf("want two closed segments and an open one: %+v, %v", j, err)
	}
	return j
}

func (j journalFiles) must(err error) {
	if err != nil {
		j.t.Helper()
		j.t.Fatal(err)
	}
}

func (j journalFiles) read(name string) []byte {
	raw, err := os.ReadFile(name)
	j.must(err)
	return raw
}

func (j journalFiles) write(name string, raw []byte) { j.must(os.WriteFile(name, raw, 0o600)) }

// frames cuts a segment into its frames.
func (j journalFiles) frames(name string) (frames [][]byte) {
	raw := j.read(name)
	for len(raw) > 0 {
		n := binary.BigEndian.Uint32(raw[20:])
		frames, raw = append(frames, raw[:n:n]), raw[n:]
	}
	return frames
}

func (j journalFiles) put(name string, frames [][]byte) { j.write(name, bytes.Join(frames, nil)) }

// edit changes the frames of a segment.
func (j journalFiles) edit(name string, change func([][]byte) [][]byte) {
	j.put(name, change(j.frames(name)))
}

// flip turns one bit of frame n (from the end if negative) at an offset of it.
func (j journalFiles) flip(name string, n, at int, mended bool) {
	j.edit(name, func(f [][]byte) [][]byte {
		x := f[(n+len(f))%len(f)]
		x[(at+len(x))%len(x)] ^= 1
		if mended {
			sum := crc32.Checksum(x[:len(x)-4], crc32.MakeTable(crc32.Castagnoli))
			binary.BigEndian.PutUint32(x[len(x)-4:], sum)
		}
		return f
	})
}

// again decodes frame n of a segment, changes it and encodes it, so that it is right in itself.
func (j journalFiles) again(name string, n int, change func(*record.Record)) {
	j.edit(name, func(f [][]byte) [][]byte {
		i := (n + len(f)) % len(f)
		r, err := record.Decode(f[i])
		j.must(err)
		change(&r)
		f[i], err = record.Encode(r)
		j.must(err)
		return f
	})
}

func (j journalFiles) cut(name string, by int64) {
	info, err := os.Stat(name)
	j.must(err)
	j.must(os.Truncate(name, info.Size()-by))
}

func (j journalFiles) last() int64 { f := j.frames(j.open); return int64(len(f[len(f)-1])) }

func (j journalFiles) add(name string, more []byte) { j.write(name, append(j.read(name), more...)) }

// damage changes the journal and may give the start narrower limits.
type damage struct {
	name string
	do   func(j journalFiles) func(*fsservice.Config)
}

func harm(name string, do func(j journalFiles)) damage {
	return damage{name, func(j journalFiles) func(*fsservice.Config) { do(j); return nil }}
}

func limit(name string, do func(j journalFiles), limit func(*fsservice.Config)) damage {
	return damage{name, func(j journalFiles) func(*fsservice.Config) { do(j); return limit }}
}

func fewFrames(c *fsservice.Config) { c.Apply.MaxFrames = 20 }
func fewBytes(c *fsservice.Config)  { c.Apply.MaxBytes = 300 << 10 }

var tails = []damage{
	harm("whole", func(journalFiles) {}),
	harm("last frame one byte short", func(j journalFiles) { j.cut(j.open, 1) }),
	harm("last frame cut in its payload", func(j journalFiles) { j.cut(j.open, j.last()-150) }),
	harm("last frame cut in its header", func(j journalFiles) { j.cut(j.open, j.last()-100) }),
	harm("last frame gone", func(j journalFiles) { j.cut(j.open, j.last()) }),
	harm("zeros after the end", func(j journalFiles) { j.add(j.open, make([]byte, 4096)) }),
	harm("text after the end", func(j journalFiles) { j.add(j.open, []byte("not a frame")) }),
	harm("last frame twice", func(j journalFiles) {
		j.edit(j.open, func(f [][]byte) [][]byte { return append(f, f[len(f)-1]) })
	}),
	harm("another OPEN at the end", func(j journalFiles) { j.edit(j.open, func(f [][]byte) [][]byte { return append(f, f[0]) }) }),
	harm("open segment is empty", func(j journalFiles) { j.write(j.open, nil) }),
	harm("open segment is a part of its OPEN", func(j journalFiles) { j.write(j.open, j.read(j.open)[:50]) }),
	harm("open segment is a long part of its OPEN", func(j journalFiles) { j.write(j.open, j.read(j.open)[:160]) }),
	harm("open segment is gone", func(j journalFiles) { j.must(os.Remove(j.open)) }),
	harm("last SEAL is not published", func(j journalFiles) {
		j.must(os.Remove(j.open))
		last := j.closed[len(j.closed)-1]
		j.must(os.Rename(last, last[:len(last)-len("00000000000000000000.hfj")]+"open.hfj"))
	}),
}

var flips = []damage{
	harm("bit in the first frame", func(j journalFiles) { j.flip(j.closed[0], 0, 150, false) }),
	harm("bit in a payload", func(j journalFiles) { j.flip(j.closed[0], 5, 400, false) }),
	harm("bit in a sequence", func(j journalFiles) { j.flip(j.closed[1], 3, 60, false) }),
	harm("bit in a sum", func(j journalFiles) { j.flip(j.closed[1], -2, -1, false) }),
	harm("bit in a SEAL", func(j journalFiles) { j.flip(j.closed[1], -1, 150, false) }),
	harm("bit in the magic", func(j journalFiles) { j.flip(j.closed[1], 2, 0, false) }),
	harm("bit in a length", func(j journalFiles) { j.flip(j.closed[1], 2, 23, false) }),
	harm("bit in the last frame", func(j journalFiles) { j.flip(j.open, -1, 150, false) }),
	harm("bit under a mended sum", func(j journalFiles) { j.flip(j.closed[0], 5, -300, true) }),
	harm("bit in the last frame under a mended sum", func(j journalFiles) { j.flip(j.open, -1, -40, true) }),
	harm("bit in the header under a mended sum", func(j journalFiles) { j.flip(j.open, 2, 35, true) }),
}

var orders = []damage{
	harm("two frames changed places", func(j journalFiles) {
		j.edit(j.open, func(f [][]byte) [][]byte { f[2], f[3] = f[3], f[2]; return f })
	}),
	harm("two frames changed places in a closed one", func(j journalFiles) {
		j.edit(j.closed[0], func(f [][]byte) [][]byte { f[4], f[5] = f[5], f[4]; return f })
	}),
	harm("a frame is missing", func(j journalFiles) {
		j.edit(j.open, func(f [][]byte) [][]byte { return slices.Delete(f, 2, 3) })
	}),
	harm("segments changed places", func(j journalFiles) {
		a, b := j.read(j.closed[0]), j.read(j.closed[1])
		j.write(j.closed[0], b)
		j.write(j.closed[1], a)
	}),
	harm("first segment is gone", func(j journalFiles) { j.must(os.Remove(j.closed[0])) }),
	harm("second segment is gone", func(j journalFiles) { j.must(os.Remove(j.closed[1])) }),
	harm("all segments are gone", func(j journalFiles) {
		for _, name := range append(slices.Clone(j.closed), j.open) {
			j.must(os.Remove(name))
		}
	}),
	harm("the journal's root is gone", func(j journalFiles) {
		source, _, _ := strings.Cut(j.dir, "/source/")
		j.must(os.Rename(source+"/source", source+"/aside"))
	}),
	harm("closed segment is short", func(j journalFiles) { j.cut(j.closed[0], 7) }),
	harm("bytes after a SEAL", func(j journalFiles) { j.add(j.closed[0], []byte("x")) }),
	harm("a frame after a SEAL", func(j journalFiles) { j.add(j.closed[0], j.frames(j.open)[1]) }),
	harm("closed segment under an open name", func(j journalFiles) {
		j.must(os.Rename(j.closed[0], j.closed[0][:len(j.closed[0])-len("00000000000000000000.hfj")]+"open.hfj"))
	}),
	harm("open segment under a closed name", func(j journalFiles) {
		j.must(os.Rename(j.open, strings.Replace(j.open, "-open", "-00000000000000099999", 1)))
	}),
}

var foreigners = []damage{
	harm("last frame of another volume", func(j journalFiles) { j.again(j.open, -1, func(r *record.Record) { r.Header.Volume[3] ^= 1 }) }),
	harm("last frame of another epoch", func(j journalFiles) { j.again(j.open, -1, func(r *record.Record) { r.Header.Epoch++ }) }),
	harm("inner frame of another generation", func(j journalFiles) {
		j.again(j.closed[0], 4, func(r *record.Record) { r.Header.Generation[3] ^= 1 })
	}),
	harm("OPEN with the identity of the first segment", func(j journalFiles) {
		first, err := record.Decode(j.frames(j.closed[0])[0])
		j.must(err)
		j.again(j.open, 0, func(r *record.Record) {
			p := r.Payload.(record.SegmentOpen)
			p.Segment = first.Payload.(record.SegmentOpen).Segment
			r.Payload = p
		})
	}),
	harm("OPEN after another SEAL", func(j journalFiles) {
		j.again(j.open, 0, func(r *record.Record) {
			p := r.Payload.(record.SegmentOpen)
			seal := *p.PreviousSeal
			seal.SHA256[0] ^= 1
			p.PreviousSeal = &seal
			r.Payload = p
		})
	}),
	harm("a file that is no segment", func(j journalFiles) { j.write(filepath.Join(j.dir, "notes.txt"), []byte("x")) }),
	harm("a segment that is a link", func(j journalFiles) {
		aside := filepath.Join(filepath.Dir(j.dir), "aside")
		j.must(os.Rename(j.closed[1], aside))
		j.must(os.Symlink(aside, j.closed[1]))
	}),
	harm("a segment with two names", func(j journalFiles) { j.must(os.Link(j.closed[1], filepath.Join(filepath.Dir(j.dir), "aside"))) }),
}

// A limit is met in the middle of the journal and the damage is at its end: the damage is what is said.
var limits = []damage{
	limit("too many frames", func(journalFiles) {}, fewFrames),
	limit("too many bytes", func(journalFiles) {}, fewBytes),
	limit("too many frames, and a torn end", func(j journalFiles) { j.cut(j.open, 1) }, fewFrames),
	limit("too many bytes, and a bit in the last frame", func(j journalFiles) { j.flip(j.open, -1, 150, false) }, fewBytes),
	limit(lessThanThereIs, func(journalFiles) {}, func(c *fsservice.Config) { c.Segment.Recovery.Limits.Bytes = 300 << 10 }),
	limit("fewer segments than there are", func(journalFiles) {}, func(c *fsservice.Config) { c.Segment.Recovery.Limits.Segments = 2 }),
}

// startWay is a way in which a daemon starts the volume.
type startWay struct {
	name      string
	trim, key bool
	noRoom    bool
	short     bool // trim has dropped the first segments of the journal
	config    configOf
}

var startWays = []startWay{
	{name: "nfs-serve with the key", key: true, config: smallSegments(nfsDefault)},
	{name: "nfs-serve with the key, no room", key: true, noRoom: true, config: smallSegments(nfsDefault)},
	{name: "nfs-serve", config: smallSegments(nfsDefault)},
	{name: "nfs-serve with trim", trim: true, config: smallSegments(nfsDefault)},
	{name: "nfs-serve after a trim", trim: true, short: true, config: smallSegments(nfsDefault)},
}

type configOf = func(volumeIdentity) (fsservice.Config, error)

// smallSegments lets few files fill some segments: there are many starts here.
func smallSegments(of configOf) configOf {
	return func(v volumeIdentity) (fsservice.Config, error) {
		fc, err := of(v)
		fc.Segment.MaximumBytes = trimSegment
		return fc, err
	}
}

// smallSteps lets few files trim the journal.
func smallSteps(of configOf) configOf {
	return func(v volumeIdentity) (fsservice.Config, error) {
		fc, err := of(v)
		fc.Storage.IntervalBytes = trimInterval
		return fc, err
	}
}

var (
	anyID   = regexp.MustCompile(`[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}`)
	anyHash = regexp.MustCompile(`[0-9a-f]{64}`)
	// the index of a workspace is not always of one size
	anySize = regexp.MustCompile(`(removed a workspace.* bytes)=[0-9]+`)
	// how many checkpoints the writes made depends on the machine's load; the frame that the last one names does not
	anyEpoch = regexp.MustCompile(`checkpoint [0-9]+ names (frame|a different frame at sequence)`)
	atLimit  = regexp.MustCompile(`journal entry (\S+\.hfj): journal segment limit`)
)

// lessThanThereIs is the case whose limit is less than all segments together, but more than some of them.
const lessThanThereIs = "less journal than there is"

// anyAtLimit is s without the name of the segment that goes over such a limit: the sizes are added in the
// order in which the directory gives its entries, and that differs between tmpfs and a disk. It must be
// a segment that is there. The other cases have one segment that is to blame, and keep its name.
func anyAtLimit(t *testing.T, s string, there map[string][]byte, dir string) string {
	t.Helper()
	return atLimit.ReplaceAllStringFunc(s, func(said string) string {
		name := atLimit.FindStringSubmatch(said)[1]
		if _, ok := there[filepath.Join(dir, name)]; !ok {
			t.Errorf("%q names no segment of the journal", said)
		}
		return strings.Replace(said, name, "ANY", 1)
	})
}

// plainText is s without what differs from run to run.
func plainText(s, base string) string {
	s = strings.ReplaceAll(s, base, "BASE")
	s = anySize.ReplaceAllString(s, "$1=N")
	s = anyEpoch.ReplaceAllString(s, "checkpoint N names $1")
	return anyHash.ReplaceAllString(anyID.ReplaceAllString(s, "ID"), "HASH")
}

// leftOnDisk names the journal's files, and whether each is as it was, and what each workspace has.
func leftOnDisk(t *testing.T, c Config, before map[string][]byte) string {
	t.Helper()
	var b strings.Builder
	err := filepath.WalkDir(sourcePath(c), func(name string, d fs.DirEntry, err error) error {
		if name == sourcePath(c) && errors.Is(err, fs.ErrNotExist) {
			return nil
		}
		if err != nil || d.IsDir() {
			return err
		}
		raw, err := os.ReadFile(name)
		as := "as before"
		if old, ok := before[name]; !ok {
			as = "new"
		} else if !bytes.Equal(old, raw) {
			as = "changed"
		}
		fmt.Fprintf(&b, "    %s %d bytes, %s\n", filepath.Base(name), len(raw), as)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	spaces, err := os.ReadDir(workspacesDir(c))
	if err != nil {
		t.Fatal(err)
	}
	var lines []string
	for _, d := range spaces {
		if !d.IsDir() {
			lines = append(lines, "    "+d.Name())
			continue
		}
		var has []string
		entries, err := os.ReadDir(filepath.Join(workspacesDir(c), d.Name()))
		if err != nil {
			t.Fatal(err)
		}
		for _, e := range entries {
			n := 0
			if e.IsDir() {
				inner, err := os.ReadDir(filepath.Join(workspacesDir(c), d.Name(), e.Name()))
				if err != nil {
					t.Fatal(err)
				}
				n = len(inner)
			}
			has = append(has, fmt.Sprintf("%s(%d)", e.Name(), n))
		}
		lines = append(lines, "    workspace: "+strings.Join(has, " "))
	}
	slices.Sort(lines) // the names of workspaces are random
	return b.String() + strings.Join(lines, "\n") + "\n"
}

// damagedStart starts a copy of the volume after the damage and tells what came of it.
func damagedStart(t *testing.T, stopped Config, way startWay, d damage) string {
	t.Helper()
	base := shortBase(t)
	if err := os.CopyFS(base, os.DirFS(filepath.Dir(stopped.VolumeDir))); err != nil {
		t.Fatal(err)
	}
	c := stopped
	c.ControlDir, c.VolumeDir, c.Mountpoint = filepath.Join(base, "control"), filepath.Join(base, "volume"), filepath.Join(base, "mount")
	privateModes(t, base)
	j := journalOf(t, c)
	narrow := d.do(j)
	before := map[string][]byte{}
	names, err := filepath.Glob(filepath.Join(j.dir, "*"))
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range names {
		if before[name], err = os.ReadFile(name); err != nil {
			t.Fatal(err)
		}
	}
	var log bytes.Buffer
	old := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&log, &slog.HandlerOptions{ReplaceAttr: func(_ []string, a slog.Attr) slog.Attr {
		if a.Key == slog.TimeKey {
			return slog.Attr{}
		}
		return a
	}})))
	defer slog.SetDefault(old)
	l, err := openLocalWith(t.Context(), c, func(v volumeIdentity) (fsservice.Config, error) {
		fc, err := way.config(v)
		fc.Logf = func(string, ...any) {}
		if narrow != nil {
			narrow(&fc)
		}
		return fc, err
	})
	said := "serves"
	if err != nil {
		said = "refused: " + err.Error()
	} else {
		if l.old != nil {
			l.old.work.Wait()
		}
		if err = l.close(); err != nil {
			said += ", and the stop says " + err.Error()
		}
	}
	told := "  " + said + "\n" + indent(log.String())
	if d.name == lessThanThereIs {
		told = anyAtLimit(t, told, before, j.dir)
	}
	return plainText(told+leftOnDisk(t, c, before), base)
}

func indent(s string) string {
	var b strings.Builder
	for line := range strings.Lines(s) {
		b.WriteString("  log " + line)
	}
	return b.String()
}

// privateModes gives a copy the modes that the volume wants.
func privateModes(t *testing.T, base string) {
	t.Helper()
	err := filepath.WalkDir(base, func(name string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			return os.Chmod(name, 0o700)
		}
		return os.Chmod(name, 0o600)
	})
	if err != nil {
		t.Fatal(err)
	}
}

// stoppedVolume has three segments at least, and the workspaces of two starts that stopped cleanly, or
// with trim the one that is kept. A trim goes on beside the commands, and on a busy machine it has
// not always dropped the last segment that it may; then the volume is made anew, for the journal has
// to be the same in each run.
func stoppedVolume(t *testing.T, way startWay) Config {
	t.Helper()
	first := "00000000000000000001-"
	if way.short {
		first = "00000000000000000110-"
	}
	for range 50 {
		c := makeStopped(t, way)
		if strings.HasPrefix(filepath.Base(firstSegment(t, c)), first) {
			return c
		}
	}
	t.Fatalf("%s: no journal begins with %s", way.name, first)
	return Config{}
}

func makeStopped(t *testing.T, way startWay) Config {
	t.Helper()
	c := trimVolume(t)
	c.Trim = way.trim
	for start := range 2 {
		config := way.config
		if way.short && start == 0 {
			config = smallSteps(way.config)
		}
		l := openVolumeWith(t, c, config)
		// The first segment is of the 1 MiB that the volume was made with. The open one gets some frames.
		if way.short {
			putTailFiles(t, l, start*20, start*23+20)
		} else if start == 0 {
			putTailFiles(t, l, 0, 40)
		}
		if err := l.close(); err != nil {
			t.Fatal(err)
		}
	}
	c.RemoveOldWorkspaces = way.key
	return c
}

func TestDamagedJournals(t *testing.T) {
	space, period, now := startSpace, freedPeriod, roomNow
	t.Cleanup(func() { startSpace, freedPeriod, roomNow, roomLimit = space, period, now, context.WithDeadline })
	// Each look at the clock is a second later, so the wait for space is over after some looks, and
	// the removal has no end in real time: nothing here depends on how fast the machine is.
	roomLimit = func(ctx context.Context, _ time.Time) (context.Context, context.CancelFunc) {
		return context.WithCancel(ctx)
	}
	begin, looks := time.Now(), 0
	freedPeriod = time.Millisecond
	roomNow = func() time.Time { looks++; return begin.Add(time.Duration(looks) * time.Second) }
	var got strings.Builder
	for _, way := range startWays {
		startSpace = space
		stopped := stoppedVolume(t, way)
		if way.noRoom {
			startSpace = func(context.Context, *vfs.OS) (vfs.Space, error) { return vfs.Space{Free: 1 << 20}, nil }
		}
		damages := slices.Concat(tails, limits)
		if !way.noRoom {
			damages = slices.Concat(tails, flips, orders, foreigners, limits)
		}
		for _, d := range damages {
			fmt.Fprintf(&got, "%s: %s\n%s", way.name, d.name, damagedStart(t, stopped, way, d))
		}
	}
	const golden = "testdata/damaged-journals.golden"
	if *updateDamaged {
		if err := errors.Join(os.MkdirAll("testdata", 0o755), os.WriteFile(golden, []byte(got.String()), 0o600)); err != nil {
			t.Fatal(err)
		}
	}
	want, err := os.ReadFile(golden)
	if err != nil {
		t.Fatal(err)
	}
	compareCases(t, string(want), got.String())
}

// compareCases names each case that differs.
func compareCases(t *testing.T, want, got string) {
	t.Helper()
	split := func(s string) (names []string, texts map[string]string) {
		texts = map[string]string{}
		name := ""
		for line := range strings.Lines(s) {
			if !strings.HasPrefix(line, " ") {
				name = line
				names = append(names, name)
			}
			texts[name] += line
		}
		return names, texts
	}
	names, wants := split(want)
	seen, gots := split(got)
	if !slices.Equal(names, seen) {
		t.Errorf("the cases are not those of the file: %d and %d", len(seen), len(names))
	}
	for _, name := range names {
		if wants[name] != gots[name] {
			t.Errorf("before:\n%safter:\n%s", wants[name], gots[name])
		}
	}
}
