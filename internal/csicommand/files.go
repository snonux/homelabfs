//go:build linux

package csicommand

import (
	"crypto/tls"
	"crypto/x509"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"time"

	"golang.org/x/sys/unix"
)

// openDir opens a directory whose place nobody but root and this user can
// change: every directory above it is checked and no step is a symbolic link. The
// directory itself belongs to this user; private means mode 0700.
func openDir(path string, private bool) (*os.File, error) {
	me := uint32(os.Geteuid())
	at, name := unix.AT_FDCWD, "/"
	rest := strings.TrimPrefix(path, "/")
	for {
		last := rest == ""
		flags := unix.O_DIRECTORY | unix.O_NOFOLLOW | unix.O_CLOEXEC
		if !last {
			flags |= unix.O_PATH
		}
		fd, err := unix.Openat(at, name, flags, 0)
		if at != unix.AT_FDCWD {
			_ = unix.Close(at)
		}
		if errors.Is(err, unix.ENOTDIR) || errors.Is(err, unix.ELOOP) {
			return nil, fmt.Errorf("%s: %q is not a directory (links are refused)", path, name)
		} else if err != nil {
			return nil, &fs.PathError{Op: "open", Path: path, Err: err}
		}
		var st unix.Stat_t
		if err := unix.Fstat(fd, &st); err != nil {
			_ = unix.Close(fd)
			return nil, &fs.PathError{Op: "stat", Path: path, Err: err}
		}
		switch {
		case !last && (st.Uid != 0 && st.Uid != me || st.Mode&0o022 != 0 && st.Mode&unix.S_ISVTX == 0):
			err = fmt.Errorf("%s: its place can be changed by another user, at %q", path, name)
		case last && (st.Uid != me || st.Mode&0o022 != 0):
			err = fmt.Errorf("%s belongs to another user or can be changed by one", path)
			if private {
				err = fmt.Errorf("%w; it must have mode 0700", err)
			}
		case last && private && st.Mode&0o7777 != 0o700:
			err = fmt.Errorf("%s must have mode 0700", path)
		}
		if err != nil {
			_ = unix.Close(fd)
			return nil, err
		}
		if last {
			return os.NewFile(uintptr(fd), path), nil
		}
		at = fd
		name, rest, _ = strings.Cut(rest, "/")
	}
}

// The files of --credentials.
const (
	certificateFile = "node.crt"
	keyFile         = "node.key"
	hostCAFile      = "host-ca.crt"
)

// loadCredentials reads the node's own certificate and key and the CA of its
// host. Nothing it returns as an error has any of their contents.
func loadCredentials(path string) (cert tls.Certificate, ca *x509.Certificate, err error) {
	dir, err := openDir(path, true)
	if err != nil {
		return cert, nil, fmt.Errorf("credentials: %w", err)
	}
	defer func() { _ = dir.Close() }()
	var raw [3][]byte
	for i, name := range []string{certificateFile, keyFile, hostCAFile} {
		if raw[i], err = readCredential(dir, name, name == keyFile); err != nil {
			return cert, nil, fmt.Errorf("credentials: %w", err)
		}
	}
	defer clear(raw[1])
	if cert, err = tls.X509KeyPair(raw[0], raw[1]); err != nil {
		return cert, nil, fmt.Errorf("credentials: %s and %s: %w", certificateFile, keyFile, err)
	}
	block, rest := pem.Decode(raw[2])
	if block == nil || block.Type != "CERTIFICATE" || len(rest) != 0 {
		return cert, nil, fmt.Errorf("credentials: %s must have exactly one PEM certificate", hostCAFile)
	}
	if ca, err = x509.ParseCertificate(block.Bytes); err != nil {
		return cert, nil, fmt.Errorf("credentials: %s: %w", hostCAFile, err)
	}
	leaf, err := x509.ParseCertificate(cert.Certificate[0])
	if err != nil {
		return cert, nil, fmt.Errorf("credentials: %s: %w", certificateFile, err)
	}
	cert.Leaf = leaf
	now := time.Now()
	for name, c := range map[string]*x509.Certificate{certificateFile: leaf, hostCAFile: ca} {
		if now.Before(c.NotBefore) || now.After(c.NotAfter) {
			return cert, nil, fmt.Errorf("credentials: %s is not valid now, only from %s to %s", name, c.NotBefore.Format(time.RFC3339), c.NotAfter.Format(time.RFC3339))
		}
	}
	return cert, ca, nil
}

func readCredential(dir *os.File, name string, private bool) ([]byte, error) {
	fd, err := unix.Openat(int(dir.Fd()), name, unix.O_RDONLY|unix.O_NOFOLLOW|unix.O_NONBLOCK|unix.O_CLOEXEC, 0)
	if err != nil {
		return nil, &fs.PathError{Op: "open", Path: name, Err: err}
	}
	f := os.NewFile(uintptr(fd), name)
	defer func() { _ = f.Close() }()
	var st unix.Stat_t
	if err := unix.Fstat(fd, &st); err != nil {
		return nil, &fs.PathError{Op: "stat", Path: name, Err: err}
	}
	wide, mode := uint32(0o7022), "written by nobody else"
	if private {
		wide, mode = 0o7177, "mode 0600"
	}
	if st.Mode&unix.S_IFMT != unix.S_IFREG || st.Uid != uint32(os.Geteuid()) || st.Nlink != 1 || st.Mode&wide != 0 || st.Size > maxConfig {
		return nil, fmt.Errorf("%s must be a regular file of this user with one name, %s", name, mode)
	}
	return io.ReadAll(io.LimitReader(f, maxConfig))
}

// prepareState returns the two directories below path. It makes them only when
// nothing can have been lost: path itself is the administrator's to make, and one
// that is missing beside the other's files may have named a mount or a claim.
func prepareState(path string) (mounts, intents string, err error) {
	dir, err := openDir(path, true)
	if err != nil {
		return "", "", fmt.Errorf("state: %w", err)
	}
	defer func() { _ = dir.Close() }()
	names := []string{"mounts", "intents"}
	var missing []string
	used := false
	for _, name := range names {
		d, err := openDir(filepath.Join(path, name), true)
		if errors.Is(err, fs.ErrNotExist) {
			missing = append(missing, name)
			continue
		} else if err != nil {
			return "", "", fmt.Errorf("state: %w", err)
		}
		files, err := d.Readdirnames(1)
		_ = d.Close()
		if err != nil && !errors.Is(err, io.EOF) {
			return "", "", fmt.Errorf("state: %w", err)
		}
		used = used || len(files) != 0
	}
	for _, name := range missing {
		if used {
			return "", "", fmt.Errorf("state: %s is missing beside records in %s; it is not made again", name, path)
		}
		if err := unix.Mkdirat(int(dir.Fd()), name, 0o700); err != nil {
			return "", "", fmt.Errorf("state: %w", &fs.PathError{Op: "mkdir", Path: name, Err: err})
		}
	}
	if len(missing) != 0 {
		if err := dir.Sync(); err != nil {
			return "", "", fmt.Errorf("state: %w", err)
		}
	}
	return filepath.Join(path, names[0]), filepath.Join(path, names[1]), nil
}
