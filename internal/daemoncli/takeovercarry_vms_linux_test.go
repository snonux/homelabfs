package daemoncli

import (
	"archive/tar"
	"bytes"
	"context"
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"time"

	"git.buetow.org/homelabfs/internal/recovery/exclusion/brokerfiles"
)

// carries brings each ask of the daemon at m to the fence host and the answer back, as a person or a script does, until ctx ends.
// dir is the folder of the exchange on the VM. It says what went wrong once, and goes on: a daemon waits and asks again.
func (x *takeoverVMs) carries(ctx context.Context, m int, dir string) { //nolint:unused // the test uses it as soon as a daemon asks (ad5, T12)
	local, brought, said := x.t.TempDir(), map[string]bool{}, ""
	for ; ctx.Err() == nil; time.Sleep(time.Second) {
		err := x.carry(ctx, m, dir, local, brought)
		if err != nil && ctx.Err() == nil && err.Error() != said {
			said = err.Error()
			x.t.Logf("the carrier between %s and the fence host: %v", x.names[m], err)
		}
	}
}

func (x *takeoverVMs) carry(ctx context.Context, m int, dir, local string, brought map[string]bool) error { //nolint:unused // as carries
	// A half written ask has another name (.new-*), and ls does not show it.
	out, err := x.vm(ctx, "ssh", x.names[m], "cd "+dir+"/ask 2>/dev/null && set -- $(ls) && [ $# -gt 0 ] && exec tar -cf - \"$@\"; exit 0").Output()
	if err != nil {
		return err
	}
	if err := unpackAsks(out, filepath.Join(local, "ask")); err != nil {
		return err
	}
	_, err = brokerfiles.Serve(ctx, local, x.fences.Client())
	answers, e := os.ReadDir(filepath.Join(local, "answer"))
	if err = errors.Join(err, e); err != nil {
		return err
	}
	for _, a := range answers {
		if name := a.Name(); !brought[name] && !strings.HasPrefix(name, ".") {
			raw, err := os.ReadFile(filepath.Join(local, "answer", name)) //nolint:gosec // written by Serve
			if err != nil {
				return err
			}
			c := x.vm(ctx, "ssh", x.names[m], "umask 077; cd "+dir+"/answer && cat >.new-"+name+" && mv .new-"+name+" "+name)
			c.Stdin = bytes.NewReader(raw)
			if err := c.Run(); err != nil {
				return err
			}
			brought[name] = true
			x.t.Logf("the fence host answered %s", name)
		}
	}
	return nil
}

// unpackAsks writes the files of an archive that are not in dir yet.
func unpackAsks(archive []byte, dir string) error { //nolint:unused // as carries
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	for r := tar.NewReader(bytes.NewReader(archive)); len(archive) != 0; {
		h, err := r.Next()
		if errors.Is(err, io.EOF) {
			return nil
		}
		if err != nil {
			return err
		}
		name := filepath.Join(dir, filepath.Base(h.Name))
		if _, err := os.Lstat(name); !errors.Is(err, fs.ErrNotExist) {
			continue
		}
		raw, err := io.ReadAll(r)
		if err == nil {
			err = errors.Join(os.WriteFile(name+".part", raw, 0o600), os.Rename(name+".part", name))
		}
		if err != nil {
			return err
		}
	}
	return nil
}
