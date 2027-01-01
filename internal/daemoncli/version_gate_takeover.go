package daemoncli

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"

	"git.buetow.org/homelabfs/internal/cluster"
	"git.buetow.org/homelabfs/internal/compat"
	"git.buetow.org/homelabfs/internal/compat/inventory"
	"git.buetow.org/homelabfs/internal/normalnode"
	"git.buetow.org/homelabfs/internal/recovery/participant"
	"git.buetow.org/homelabfs/internal/recovery/promise"
	"git.buetow.org/homelabfs/internal/recovery/tornwitness"
	"git.buetow.org/homelabfs/internal/recovery/transition"
)

// --version-gate for a node that can take part in a takeover (docs/spec/Versioning.md, "EW2 version gate"). It looks at every file of the
// control directory before this start has written one. A name that this build does not know may be a store of a later one, which would go
// on without what it says; so it is refused, as the repair tool and the rollback refuse it.

// takeoverNames are the names of the control directory that such a node has beside withoutRecords.
var takeoverNames = []string{"launch-order-v1", promise.Directory, participant.Directory, participant.AskDirectory, participant.FloorDirectory,
	participant.JoinDirectory, transition.Directory, normalnode.ReportSealDirectory, normalnode.TransactionsDirectory, snapshotBookName, snapshotOldLogName,
	snapshotBookName + ".pin-doubt", cluster.FillDoneName, cluster.FillBegunName}

const (
	journalRoot = "normal-journal"
	// startParts has the images of the files, whose first bytes are a client's. Their digests stand in the starts.
	startParts = normalnode.TransactionsDirectory + "/starts/parts/"
)

// visibleSnapshots is what a dataset shows with snapdir=visible. It is no part of the directory.
const visibleSnapshots = ".zfs"

// gateFiles are the files that the configuration names, without the authority: itself, keys and certificates. None of them is opened.
func gateFiles(c Config, configFile string) []string {
	named := append(namedFiles(c, configFile), filepath.Join(c.ControlDir, "config.json")) // that one may also lie there unused
	file, err := filepath.Abs(configFile)
	if dir, err2 := filepath.EvalSymlinks(filepath.Dir(file)); configFile != "" && errors.Join(err, err2) == nil {
		named = append(named, filepath.Join(dir, filepath.Base(file))) // control_dir is without links
	}
	return named
}

// knownControlName says whether this build writes name into a control directory. An unfinished file has .tmp behind its name.
func knownControlName(c Config, name string) bool {
	name = strings.TrimSuffix(name, ".tmp")
	admin := strings.HasPrefix(name, "admin-") && (strings.HasSuffix(name, ".sock") || strings.HasSuffix(name, ".audit.jsonl"))
	return filepath.Dir(c.AllOriginAuthority) == c.ControlDir && besideAuthority(c, name) || admin || isRecordFile(name) ||
		slices.Contains(withoutRecords, name) || slices.Contains(takeoverNames, name)
}

func besideAuthority(c Config, name string) bool {
	authority := filepath.Base(c.AllOriginAuthority)
	return name == authority || strings.HasPrefix(name, authority+".")
}

func knownJournalName(name string) bool {
	return tornwitness.IsTree(name) || strings.HasPrefix(name, "snapshot-let-go-") && strings.HasSuffix(name, ".log")
}

func inventoryTakeover(c Config, configFile string, reader inventory.Reader) (retErr error) {
	root, err := os.OpenRoot(c.ControlDir)
	if err != nil {
		return err
	}
	defer func() { retErr = errors.Join(retErr, root.Close()) }()
	named := gateFiles(c, configFile)
	isNamed := func(p string) bool { return slices.Contains(named, filepath.Join(c.ControlDir, p)) }
	for dir, known := range map[string]func(string) bool{
		".":         func(name string) bool { return name == visibleSnapshots || isNamed(name) || knownControlName(c, name) },
		journalRoot: knownJournalName,
	} {
		entries, err := fs.ReadDir(root.FS(), dir)
		if err != nil {
			return err
		}
		for _, e := range entries {
			if !known(e.Name()) {
				return fmt.Errorf("UNSUPPORTED_VERSION: %s: this build does not know the name. If it is no part of HomelabFS, move it out of control_dir", path.Join(dir, e.Name()))
			}
		}
	}
	bound := false
	err = fs.WalkDir(root.FS(), ".", func(p string, d fs.DirEntry, err error) error {
		switch {
		case p == visibleSnapshots && err == nil && d.IsDir():
			return fs.SkipDir
		case err != nil || d.IsDir():
			return err
		case isNamed(p):
			return nil
		case d.Type() == fs.ModeSocket && !strings.Contains(p, "/"): // of a daemon that was killed; this start removes it
			return nil
		case d.Type().IsRegular() && (strings.HasSuffix(p, ".tmp") || strings.HasPrefix(p, startParts)): // nothing relied on an unfinished file
			return nil
		}
		f, err := classifyTakeoverFile(root.FS(), p, d, reader)
		bound = bound || f.Path == "cluster.json"
		return refusedFile(f, err)
	})
	if err == nil && !bound {
		err = errors.New("missing cluster.json in normal control tree")
	}
	if err == nil && filepath.Dir(c.AllOriginAuthority) != c.ControlDir {
		err = inventoryAuthority(c, named, reader)
	}
	return err
}

func refusedFile(f inventory.Finding, err error) error {
	if err == nil && f.Outcome != compat.OutcomeSupported {
		return errors.New(f.String())
	}
	return err
}

// inventoryAuthority looks at the authority and the files beside it, if they lie outside of the control directory.
func inventoryAuthority(c Config, named []string, reader inventory.Reader) (retErr error) {
	dir := filepath.Dir(c.AllOriginAuthority)
	root, err := os.OpenRoot(dir)
	if err != nil {
		return err
	}
	defer func() { retErr = errors.Join(retErr, root.Close()) }()
	entries, err := fs.ReadDir(root.FS(), ".")
	if err != nil {
		return err
	}
	for _, e := range entries {
		if !besideAuthority(c, e.Name()) || !e.Type().IsRegular() || strings.HasSuffix(e.Name(), ".tmp") || slices.Contains(named, filepath.Join(dir, e.Name())) {
			continue
		}
		if err := refusedFile(inventory.ClassifyKept(root.FS(), e.Name(), reader.Caps)); err != nil {
			return fmt.Errorf("in %s: %w", dir, err)
		}
	}
	return nil
}

// classifyTakeoverFile gives a frame, a binding and a launch to their readers of Versioning S6, S7 and S27, and all else to that of S30.
func classifyTakeoverFile(root fs.FS, p string, d fs.DirEntry, reader inventory.Reader) (inventory.Finding, error) {
	tree, rest, _ := strings.Cut(strings.TrimPrefix(p, journalRoot+"/"), "/")
	frames := strings.HasPrefix(p, journalRoot+"/") && (tree == "origin-v3" || tree == "replica-v3")
	if !frames && p != "cluster.json" && !strings.HasPrefix(p, incarnationsName+"/") && d.Type().IsRegular() {
		return inventory.ClassifyKept(root, p, reader.Caps)
	}
	if frames && !journalIdentity(p, reader) {
		return inventory.Finding{}, fmt.Errorf("FOREIGN journal path %q (%s)", p, rest)
	}
	return inventory.ClassifyOne(root, p, d, reader)
}
