// Package brokerfiles carries the calls of exclusion.Broker as files. The broker has no socket and no network (Takeover, part 11),
// so a person or a script brings each ask to its host and the answer back.
//
//	<dir>/ask/<kind>-<32 hex>     what waits for its answer; the node removes it once it waits no more
//	<dir>/answer/<the same name>  the answer
//
// A question or a request stays until its answer comes, so a carrier may take any time, and the node takes what comes late. Whether a
// guard still stands is asked anew by each call. The name is in the ask, and the answer names the digest of the ask: so no answer counts
// for another ask, also if that has the same question. A file is complete once it has its name.
//
// The directory belongs to the user of the daemon alone. An attestation and a recorded stop are signed; the word that a guard
// still stands, that a stop is not recorded and that one ended UNKNOWN are not, and count as far as who can write there is trusted.
package brokerfiles

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"git.buetow.org/homelabfs/internal/journal/record"
)

const (
	kindSubmit   = "submit"
	kindRecorded = "recorded-stop"
	kindCurrent  = "current"

	askDir, answerDir = "ask", "answer"
	version           = 2 // 1 had no name in the ask
	maxFile           = 4 << 20
	maxReason         = 512
)

// fileName is what ReadDir may show here: nothing else is an ask, a half written one least of all.
var fileName = regexp.MustCompile(`^(submit|recorded-stop|current)-[0-9a-f]{32}$`)

// ErrInvalid is a file that is none of these, or a directory that others can write.
var ErrInvalid = errors.New("brokerfiles: refused")

// ask is one call: the exact request, codec.EncodeStopQuestion or codec.EncodeGuardAsk.
type ask struct {
	Version int    `json:"version"`
	Name    string `json:"name"` // of its file
	Kind    string `json:"kind"`
	Body    []byte `json:"body"`
}

func (q ask) check(name string) error {
	if at := fileName.FindStringSubmatch(name); q.Version != version || q.Name != name || at == nil || at[1] != q.Kind {
		return fmt.Errorf("%w: %s is no ask of this version under its own name", ErrInvalid, name)
	}
	return nil
}

// answer has exactly one of its results. Error says nothing about any guest: the same call may be made again.
type answer struct {
	Version    int    `json:"version"`
	Ask        string `json:"ask_sha256"`
	Signed     []byte `json:"signed,omitempty"` // an attestation, or a recorded stop
	Unknown    bool   `json:"unknown,omitempty"`
	NotStopped bool   `json:"not_stopped,omitempty"`
	Current    bool   `json:"current,omitempty"`
	Error      string `json:"error,omitempty"`
	Reason     string `json:"reason,omitempty"` // of Unknown and NotStopped
}

// check refuses an answer that is none, or none to a call of kind.
func (a answer) check(kind string, sent []byte) error {
	n := 0
	for _, is := range []bool{len(a.Signed) > 0, a.Unknown, a.NotStopped, a.Current, a.Error != ""} {
		if is {
			n++
		}
	}
	fits := a.Error != ""
	switch kind {
	case kindSubmit:
		fits = fits || a.Unknown || len(a.Signed) > 0
	case kindRecorded:
		fits = fits || a.NotStopped || len(a.Signed) > 0
	case kindCurrent:
		fits = fits || a.Current
	}
	if a.Version != version || n != 1 || !fits || len(a.Reason) > maxReason || len(a.Error) > maxReason {
		return fmt.Errorf("%w: this is no answer to a call %s", ErrInvalid, kind)
	}
	if a.Ask != digest(sent) {
		return fmt.Errorf("%w: the answer is to another ask", ErrInvalid)
	}
	return nil
}

func digestOf(kind string, body []byte) record.Hash {
	return sha256.Sum256(append([]byte(kind+"\x00"), body...))
}

func digest(b []byte) string { h := record.Hash(sha256.Sum256(b)); return hex.EncodeToString(h[:]) }

func newName(kind string) (string, error) {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", err
	}
	return kind + "-" + hex.EncodeToString(b[:]), nil
}

// prepare makes the two directories, and refuses a place that somebody else can write.
func prepare(dir string) error {
	if !filepath.IsAbs(dir) {
		return fmt.Errorf("%w: %s is no absolute path", ErrInvalid, dir)
	}
	for _, d := range []string{dir, filepath.Join(dir, askDir), filepath.Join(dir, answerDir)} {
		if err := os.Mkdir(d, 0o700); err != nil && !errors.Is(err, fs.ErrExist) {
			return err
		}
		st, err := os.Lstat(d)
		if err != nil {
			return err
		}
		if !st.IsDir() || st.Mode().Perm()&0o022 != 0 {
			return fmt.Errorf("%w: %s has to be a directory that nobody else can write", ErrInvalid, d)
		}
	}
	return nil
}

// write gives v its name only when all of it is on the disk. named is whether it may have that name now.
func write(dir, name string, v any) (raw []byte, named bool, err error) {
	if raw, err = json.Marshal(v); err != nil {
		return nil, false, err
	}
	f, err := os.CreateTemp(dir, ".new-*")
	if err != nil {
		return nil, false, err
	}
	_, err = f.Write(raw)
	if err = errors.Join(err, f.Sync(), f.Close()); err != nil {
		return nil, false, errors.Join(err, os.Remove(f.Name()))
	}
	return raw, true, errors.Join(os.Rename(f.Name(), filepath.Join(dir, name)), syncDir(dir))
}

func syncDir(dir string) error {
	d, err := os.Open(dir)
	if err != nil {
		return err
	}
	return errors.Join(d.Sync(), d.Close())
}

// read is strict: a field that this build does not know is refused.
func read(dir, name string, v any) (raw []byte, err error) {
	f, err := os.Open(filepath.Join(dir, name))
	if err != nil {
		return nil, err
	}
	defer func() { err = errors.Join(err, f.Close()) }()
	if raw, err = io.ReadAll(io.LimitReader(f, maxFile+1)); err != nil {
		return nil, err
	}
	d := json.NewDecoder(bytes.NewReader(raw))
	d.DisallowUnknownFields()
	if err := d.Decode(v); err != nil || len(raw) > maxFile || d.More() {
		return nil, fmt.Errorf("%w: %s cannot be read: %v", ErrInvalid, name, err)
	}
	return raw, nil
}

func cut(s string) string {
	s = strings.ToValidUTF8(s, "?")
	if len(s) > maxReason {
		s = strings.ToValidUTF8(s[:maxReason], "")
	}
	return s
}

// names are the asks in dir, in the order of their names.
func names(ctx context.Context, dir string) (out []string, err error) {
	all, err := os.ReadDir(dir)
	for _, e := range all {
		if e.Type().IsRegular() && fileName.MatchString(e.Name()) {
			out = append(out, e.Name())
		}
	}
	return out, errors.Join(err, ctx.Err())
}
