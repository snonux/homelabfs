package canary

import (
	"archive/tar"
	"cmp"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"path"
	"slices"
)

// seenFile is one name as the client saw it, or as the restored directory has it.
type seenFile struct {
	Kind     string `json:"kind"`
	Mode     int64  `json:"mode"`
	UID      int    `json:"uid"`
	GID      int    `json:"gid"`
	Modified int64  `json:"modified"` // nanoseconds
	SHA256   string `json:"sha256"`
	Target   string `json:"target"`
	Same     string `json:"same"` // the first name of the same file, by the order of names, if it has another one
}

// compare holds the restored directory against the list of the client.
func compare(r *Runner, _ []byte) (map[string]string, error) {
	raw, err := os.ReadFile(r.kept("oracle"))
	if err != nil {
		return nil, err
	}
	want := map[string]seenFile{}
	if err := json.Unmarshal(raw, &want); err != nil {
		return nil, err
	}
	f, err := os.Open(r.kept("files"))
	if err != nil {
		return nil, err
	}
	defer func() { _ = f.Close() }()
	got, err := unpacked(f)
	if err != nil {
		return nil, err
	}
	return nil, same(want, got)
}

// same gives up to ten differences.
func same(want, got map[string]seenFile) error {
	if len(want) < 2 {
		return errors.New("the client saw no file, so this compares nothing")
	}
	top := want["."]
	top.Mode = 0o700 // it stays closed to others
	var errs []error
	for _, name := range slices.Sorted(maps.Keys(want)) {
		e, is := want[name], got[name]
		if name == "." {
			e = top
		}
		if e.Kind == "symlink" { // a system gives a link the mode that it likes
			e.Mode = is.Mode
		}
		if is != e {
			errs = append(errs, fmt.Errorf("%q is %+v, and the client saw %+v", name, is, e))
		}
	}
	for _, name := range slices.Sorted(maps.Keys(got)) {
		if _, ok := want[name]; !ok {
			errs = append(errs, fmt.Errorf("%q is there, which the client never saw", name))
		}
	}
	return errors.Join(errs[:min(len(errs), 10)]...)
}

func unpacked(r io.Reader) (map[string]seenFile, error) {
	all, links := map[string]seenFile{}, map[string]string{}
	for t := tar.NewReader(r); ; {
		h, err := t.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return nil, err
		}
		e := seenFile{Kind: "file", Mode: h.Mode & 0o7777, UID: h.Uid, GID: h.Gid, Modified: h.ModTime.UnixNano(), Target: h.Linkname}
		switch h.Typeflag {
		case tar.TypeDir:
			e.Kind = "directory"
		case tar.TypeSymlink:
			e.Kind = "symlink"
		case tar.TypeLink:
			links[path.Clean(h.Name)] = path.Clean(h.Linkname)
			continue
		case tar.TypeReg:
			sum := sha256.New()
			if _, err := io.Copy(sum, t); err != nil {
				return nil, err
			}
			e.SHA256 = hex.EncodeToString(sum.Sum(nil))
		default:
			return nil, fmt.Errorf("%q is of the kind %q", h.Name, h.Typeflag)
		}
		all[path.Clean(h.Name)] = e
	}
	first := map[string]string{} // of each file with more names, the one that comes first
	for name, of := range links {
		first[of] = min(name, of, cmp.Or(first[of], of))
	}
	for name, of := range links {
		e, ok := all[of]
		if !ok {
			return nil, fmt.Errorf("%q is a link to %q, which is not there", name, of)
		}
		e.Same = first[of]
		all[name] = e
	}
	for of, name := range first {
		e := all[of]
		e.Same = name
		all[of] = e
	}
	return all, nil
}
