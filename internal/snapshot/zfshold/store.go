package zfshold

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
)

// Dir is a Store in a directory that exists: SET-NODE-ROLE.entry.json for
// the manifest and SET-NODE-ROLE.ack.json for the sequencer. It never replaces a
// file.
type Dir string

// EntryFile and AckFile name the files of a component.
func (d Dir) EntryFile(k Key) string { return d.file(k, "entry") }

func (d Dir) AckFile(k Key) string { return d.file(k, "ack") }

func (d Dir) file(k Key, what string) string {
	return filepath.Join(string(d), k.Set+"-"+k.Node+"-"+k.Role+"."+what+".json")
}

// Load implements Store.
func (d Dir) Load(k Key) ([]byte, error) {
	raw, err := os.ReadFile(d.EntryFile(k))
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	return raw, err
}

// Save implements Store. The entry goes first: an ack without it could not be
// matched by any manifest.
func (d Dir) Save(c Component) error {
	if err := d.write(d.EntryFile(c.Key), c.Entry); err != nil {
		return err
	}
	return d.write(d.AckFile(c.Key), c.Ack)
}

// write makes a file with these bytes durable under its name. A file that is
// there must have the same bytes; its sync is repeated, because the run that
// wrote it may have died before.
func (d Dir) write(name string, raw []byte) error {
	old, err := os.ReadFile(name)
	switch {
	case err == nil && string(old) != string(raw):
		return fmt.Errorf("%s says something else; it is left alone", name)
	case err == nil:
		return errors.Join(syncPath(name), syncPath(string(d)))
	case !errors.Is(err, fs.ErrNotExist):
		return err
	}
	f, err := os.CreateTemp(string(d), ".hold-*")
	if err != nil {
		return err
	}
	defer func() { _ = os.Remove(f.Name()) }() // the file keeps its real name
	_, err = f.Write(raw)
	if err = errors.Join(err, f.Sync(), f.Close()); err != nil {
		return err
	}
	// A link, not a rename: of two runs at once only the first gets the name.
	if err := os.Link(f.Name(), name); errors.Is(err, fs.ErrExist) {
		return fmt.Errorf("%s was written by another run meanwhile; run the command again", name)
	} else if err != nil {
		return err
	}
	return syncPath(string(d))
}

func syncPath(name string) error {
	f, err := os.Open(name)
	if err != nil {
		return err
	}
	return errors.Join(f.Sync(), f.Close())
}
