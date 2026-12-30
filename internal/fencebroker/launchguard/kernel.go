package launchguard

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"slices"
	"strings"

	"golang.org/x/sys/unix"

	"git.buetow.org/homelabfs/internal/fencebroker"
	"git.buetow.org/homelabfs/internal/journal/record"
)

// machineFile has the random UUID that the installation draws once for this machine (docs/lab/Fence-store.md). It is outside
// the store, its copy and the dataset of the guests, so none of them takes it along to another machine.
const machineFile = "/etc/homelabfs-fence-machine"

// ReadKernel asks the running kernel which machine this is and in which boot. The boot is the kernel's own random ID, never
// the time of the boot: that moves with the clock. The machine is the UUID of its firmware together with that of the installed system and
// the drawn one. Some boards share the first; FreeBSD takes the first for the second as a rule, so it adds nothing then; and a disk
// takes the other two along to another machine. What is missing or empty is an error.
func ReadKernel() (fencebroker.Kernel, error) {
	firmware, system, boot, err := readKernel()
	if err != nil {
		return fencebroker.Kernel{}, err
	}
	drawn, err := readMachine(machineFile, 0)
	if err != nil {
		return fencebroker.Kernel{}, err
	}
	return kernelOf(firmware, system, drawn, boot)
}

// readMachine reads the drawn UUID from a file that only root, or uid in a test, can write.
func readMachine(path string, uid int) (string, error) {
	f, err := os.OpenFile(path, os.O_RDONLY|unix.O_NOFOLLOW|unix.O_NONBLOCK, 0)
	if err != nil {
		return "", fmt.Errorf("the drawn UUID of this machine: %w", err)
	}
	defer func() { _ = f.Close() }() // it was only read
	var st unix.Stat_t
	if err := unix.Fstat(int(f.Fd()), &st); err != nil {
		return "", fmt.Errorf("%s: %w", path, err)
	}
	if st.Mode&unix.S_IFMT != unix.S_IFREG || int(st.Uid) != uid || st.Mode&0o022 != 0 {
		return "", fmt.Errorf("%s has to be a file that only its owner, user %d, can write", path, uid)
	}
	raw, err := io.ReadAll(io.LimitReader(f, 64))
	return strings.TrimSuffix(string(raw), "\n"), err
}

func kernelOf(firmware, system, drawn string, boot []byte) (k fencebroker.Kernel, err error) {
	h := sha256.New()
	h.Write([]byte("HFS fence host\x00"))
	var ids [3]record.UUID
	for i, id := range []string{firmware, system, drawn} {
		if ids[i], err = parseUUID(id); err != nil {
			return k, fmt.Errorf("the firmware has the UUID %q, the system %q, and %q was drawn: one is none", firmware, system, drawn)
		}
		h.Write(ids[i][:])
	}
	if ids[2] == ids[0] || ids[2] == ids[1] {
		return k, fmt.Errorf("the UUID %q was not drawn: the firmware or the system has the same", drawn)
	}
	if len(boot) != len(k.Boot) || record.UUID(boot) == (record.UUID{}) {
		return k, fmt.Errorf("the boot ID has %d bytes, or only zeros", len(boot))
	}
	k.Boot = record.UUID(boot)
	h.Sum(k.Host[:0])
	return k, nil
}

// parseUUID refuses the two that stand for none.
func parseUUID(s string) (u record.UUID, err error) {
	raw, err := hex.DecodeString(strings.ReplaceAll(s, "-", ""))
	if err != nil || len(raw) != len(u) || slices.Max(raw) == 0 || slices.Min(raw) == 0xff { // so says firmware that has none
		return u, errors.New("no UUID")
	}
	return record.UUID(raw), nil
}
