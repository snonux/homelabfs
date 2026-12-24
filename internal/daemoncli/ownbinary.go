package daemoncli

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"runtime"
	"sync"
)

// ownBinarySHA256 is the SHA-256 of the program that this process runs, not of what is
// installed under its name now. nfs-serve asks at its start; the answer is kept for the
// life of the process.
var ownBinarySHA256 = sync.OnceValues(func() (string, error) {
	if runtime.GOOS == "linux" {
		// The link leads to the running file itself, also after it was replaced.
		return binarySHA256(func() (string, error) { return "/proc/self/exe", nil })
	}
	return binarySHA256(os.Executable)
})

// binarySHA256 hashes the file that path names. FreeBSD tells a process only the path of
// its program, and only while that path still leads to the running file. So path is asked
// again once the file is open: if it was replaced between, there is no answer, never the
// digest of the new file. A running program cannot be written to, so the open file stays
// as it is.
func binarySHA256(path func() (string, error)) (string, error) {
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
	if _, err := io.Copy(h, f); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}
