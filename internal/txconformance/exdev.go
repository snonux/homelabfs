//go:build unix

package txconformance

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"syscall"
)

// DistinctMounts reports whether two existing directories have different
// st_dev values, which is how distinct mounts present themselves.
func DistinctMounts(a, b string) (bool, error) {
	devA, err := device(a)
	if err != nil {
		return false, err
	}
	devB, err := device(b)
	if err != nil {
		return false, err
	}
	return devA != devB, nil
}

func device(path string) (uint64, error) {
	info, err := os.Stat(path)
	if err != nil {
		return 0, err
	}
	stat, ok := info.Sys().(*syscall.Stat_t)
	if !ok {
		return 0, fmt.Errorf("%s: no stat device", path)
	}
	return uint64(stat.Dev), nil //nolint:unconvert // Dev's width differs by platform
}

type crossMountCase struct {
	name   string
	create func(path string) error
	cross  func(src, dst string) error
	verify func(path string) error
}

const exdevPayload = "hfs-txconformance-exdev"

func crossMountCases() []crossMountCase {
	file := func(p string) error { return os.WriteFile(p, []byte(exdevPayload), 0o600) }
	sameFile := func(p string) error {
		data, err := os.ReadFile(p)
		if err == nil && string(data) != exdevPayload {
			err = fmt.Errorf("source bytes changed to %q", data)
		}
		return err
	}
	return []crossMountCase{
		{"exdev/rename-file", file, os.Rename, sameFile},
		{"exdev/link-file", file, os.Link, sameFile},
		{"exdev/rename-directory", func(p string) error {
			if err := os.Mkdir(p, 0o700); err != nil {
				return err
			}
			return file(filepath.Join(p, "child"))
		}, os.Rename, func(p string) error { return sameFile(filepath.Join(p, "child")) }},
		{"exdev/rename-symlink", func(p string) error { return os.Symlink(exdevPayload, p) }, os.Rename, func(p string) error {
			text, err := os.Readlink(p)
			if err == nil && text != exdevPayload {
				err = fmt.Errorf("symlink text changed to %q", text)
			}
			return err
		}},
	}
}

// CrossMountPOSIX checks that ordinary POSIX rename and link between two
// distinct mounts report EXDEV and leave both sides unchanged. Each case uses
// fresh run-owned directories beneath dirA and dirB, removes them after a pass
// and preserves them after a failure. It never mounts anything.
func CrossMountPOSIX(dirA, dirB string) []Result {
	distinct, err := DistinctMounts(dirA, dirB)
	var results []Result
	for _, c := range crossMountCases() {
		result := Result{Case: c.name, Family: "exdev", Status: Pass}
		switch {
		case err != nil:
			result.Status, result.Detail = Fail, err.Error()
		case !distinct:
			result.Status, result.Detail = Fail, "both directories are on the same mount"
		default:
			if detail := runCrossMount(c, dirA, dirB); detail != "" {
				result.Status, result.Detail = Fail, detail
			}
		}
		results = append(results, result)
	}
	return results
}

func runCrossMount(c crossMountCase, dirA, dirB string) string {
	runA, err := os.MkdirTemp(dirA, "hfs-txconf-exdev-")
	if err != nil {
		return err.Error()
	}
	runB, err := os.MkdirTemp(dirB, "hfs-txconf-exdev-")
	if err != nil {
		return fmt.Sprintf("%v (preserved %s)", err, runA)
	}
	if err := crossMount(c, runA, runB); err != nil {
		return fmt.Sprintf("%v (preserved %s and %s)", err, runA, runB)
	}
	if err := errors.Join(os.RemoveAll(runA), os.RemoveAll(runB)); err != nil {
		return "cleanup: " + err.Error()
	}
	return ""
}

func crossMount(c crossMountCase, runA, runB string) error {
	src, dst := filepath.Join(runA, "source"), filepath.Join(runB, "destination")
	if err := c.create(src); err != nil {
		return fmt.Errorf("create: %w", err)
	}
	if err := c.cross(src, dst); !errors.Is(err, syscall.EXDEV) {
		return fmt.Errorf("cross-mount call returned %v, want EXDEV", err)
	}
	if err := c.verify(src); err != nil {
		return fmt.Errorf("source after EXDEV: %w", err)
	}
	if _, err := os.Lstat(dst); !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("destination after EXDEV: %v, want absent", err)
	}
	return nil
}
