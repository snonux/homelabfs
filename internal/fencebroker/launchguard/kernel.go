package launchguard

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"slices"
	"strings"

	"git.buetow.org/homelabfs/internal/fencebroker"
	"git.buetow.org/homelabfs/internal/journal/record"
)

// ReadKernel asks the running kernel which machine this is and in which boot. The boot is the kernel's own random ID, never
// the time of the boot: that moves with the clock. The machine is the UUID of its firmware together with that of the installed system: some
// boards share the first, and a disk takes the second along to another machine. What is missing or empty is an error.
func ReadKernel() (fencebroker.Kernel, error) {
	firmware, system, boot, err := readKernel()
	if err != nil {
		return fencebroker.Kernel{}, err
	}
	return kernelOf(firmware, system, boot)
}

func kernelOf(firmware, system string, boot []byte) (k fencebroker.Kernel, err error) {
	h := sha256.New()
	h.Write([]byte("HFS fence host\x00"))
	for _, id := range []string{firmware, system} {
		raw, err := parseUUID(id)
		if err != nil {
			return k, fmt.Errorf("the firmware has the UUID %q, the system %q: one is none", firmware, system)
		}
		h.Write(raw[:])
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
