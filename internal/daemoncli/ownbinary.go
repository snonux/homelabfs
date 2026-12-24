package daemoncli

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"runtime"
	"sync"
	"sync/atomic"
	"time"
)

// ownBinaryTimeout bounds the reading of the own program. A test replaces it.
var ownBinaryTimeout = time.Minute

// takeOwnBinary is ownBinarySHA256; a test replaces it.
var takeOwnBinary = ownBinarySHA256

// ownBinary is what nfs-status says of the program that this process runs. nfs-serve
// takes the digest only once the export answers and never waits for it: it reads the
// whole file, from a disk that may be slow or hang. This is not the supervisor's look at
// its program (supervisor.sameProgram), which compares the file's identity before a start
// and reads nothing.
type ownBinary struct {
	digest atomic.Value // string; none until it is known
}

// SHA256 is empty until the digest is known, and stays so if it could not be taken.
func (b *ownBinary) SHA256() string {
	digest, _ := b.digest.Load().(string)
	return digest
}

// start takes the digest in the background. The function that it returns gives up and
// does not wait for the disk: a read that hangs is left behind and is not heard any more.
func (b *ownBinary) start(ctx context.Context, take func(context.Context) (string, error), logger *slog.Logger) (stop func()) {
	ctx, cancel := context.WithTimeout(ctx, ownBinaryTimeout)
	var listening sync.WaitGroup
	listening.Go(func() {
		type taken struct {
			digest string
			err    error
		}
		done := make(chan taken, 1)
		go func() {
			digest, err := take(ctx)
			done <- taken{digest, err}
		}()
		var r taken
		select {
		case r = <-done:
		case <-ctx.Done():
			r.err = ctx.Err()
		}
		switch {
		case r.err == nil:
			b.digest.Store(r.digest)
		case !errors.Is(ctx.Err(), context.Canceled): // else the daemon is ending
			logger.Warn("nfs-status will not name this daemon's binary", "error", r.err)
		}
	})
	return func() { cancel(); listening.Wait() }
}

// ownBinarySHA256 is the SHA-256 of the program that this process runs, not of what is
// installed under its name now.
func ownBinarySHA256(ctx context.Context) (string, error) {
	if runtime.GOOS == "linux" {
		// The link leads to the running file itself, also after it was replaced.
		return binarySHA256(ctx, func() (string, error) { return "/proc/self/exe", nil })
	}
	return binarySHA256(ctx, os.Executable)
}

// binarySHA256 hashes the file that path names, until ctx ends. path is asked again once the
// file is open, and another answer or none means that the program was replaced: then there is
// no digest.
//
// That is not a proof on FreeBSD, which tells a process only a path. The kernel checks that
// the name by which the program was started still leads to the running file; if it does not,
// it answers from its name cache, unchecked. So the path can name another file if something
// was mounted over the program's directory, if the process has another root directory than
// the file (chroot), or if the program was replaced and put back between the two questions.
// Then this is the digest of that other file. Whoever compares it with a candidate is misled
// only if the other file is the candidate.
func binarySHA256(ctx context.Context, path func() (string, error)) (string, error) {
	name, err := path()
	if err != nil {
		return "", err
	}
	f, err := os.Open(name)
	if err != nil {
		return "", err
	}
	defer func() { _ = f.Close() }()
	again, err := path()
	if err != nil {
		return "", fmt.Errorf("the program was replaced: %w", err)
	}
	if again != name {
		return "", errors.New("the program was replaced")
	}
	h := sha256.New()
	for {
		if err := ctx.Err(); err != nil {
			return "", err
		}
		switch _, err := io.CopyN(h, f, 1<<20); {
		case err == io.EOF:
			return hex.EncodeToString(h.Sum(nil)), nil
		case err != nil:
			return "", err
		}
	}
}
