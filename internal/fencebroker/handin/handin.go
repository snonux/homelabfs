// Package handin carries the launch of a guest from its host into the guest (task mb5; docs/spec/Takeover/11-broker-process.md, "How
// a guest learns its launch"). The host writes it into the firmware tables (SMBIOS) of the machine that it starts, so it comes with
// that very start, is on no disk, and is gone with the machine. A guest that nobody started in this way finds none.
//
// It permits nothing. Whether a guest may start is the business of launchguard alone, before any of this is written.
package handin

import (
	"encoding/hex"
	"errors"
	"fmt"
	"strings"

	"golang.org/x/sys/unix"

	"git.buetow.org/homelabfs/internal/fencebroker/codec"
	"git.buetow.org/homelabfs/internal/journal/record"
)

// ErrNone: the firmware does not say in which launch of which guest this is.
var ErrNone = errors.New("handin: the host handed in no launch")

// Text is what the system information of the firmware says for t: the serial number names the launch, the SKU the machine and its node.
// A serial number of this form is what the guests of the takeover tests had before there was a SKU.
func Text(t codec.Target) (serial, sku string) {
	return pair(t.Launch.Incarnation, t.Launch.Launch), pair(t.VM, t.Launch.Node)
}

// Bhyve is the configuration file for bhyve's -k that hands t in (bhyve_config(5)).
func Bhyve(t codec.Target) []byte {
	serial, sku := Text(t)
	return []byte("system.serial_number=" + serial + "\nsystem.sku=" + sku + "\n")
}

func pair(a, b record.UUID) string { return hex.EncodeToString(a[:]) + "." + hex.EncodeToString(b[:]) }

// parse takes what Text makes, and nothing else.
func parse(serial, sku string) (t codec.Target, err error) {
	for _, p := range []struct {
		text string
		a, b *record.UUID
	}{{serial, &t.Launch.Incarnation, &t.Launch.Launch}, {sku, &t.VM, &t.Launch.Node}} {
		a, b, _ := strings.Cut(p.text, ".")
		if len(a) != 32 || len(b) != 32 {
			return codec.Target{}, fmt.Errorf("%w: the firmware says %.80q", ErrNone, p.text)
		}
		_, err1 := hex.Decode(p.a[:], []byte(a))
		_, err2 := hex.Decode(p.b[:], []byte(b))
		if err1 != nil || err2 != nil || !p.a.Valid() || !p.b.Valid() || pair(*p.a, *p.b) != p.text {
			return codec.Target{}, fmt.Errorf("%w: the firmware says %.80q", ErrNone, p.text)
		}
	}
	return t, nil
}

// EmptiedByBoot refuses a directory whose files are still there after the next boot.
func EmptiedByBoot(dir string) error {
	var st unix.Statfs_t
	if err := unix.Statfs(dir, &st); err != nil {
		return fmt.Errorf("%s: %w", dir, err)
	}
	if !inMemory(&st) {
		return fmt.Errorf("%s is no file system in memory (tmpfs), so a file there would outlive a boot", dir)
	}
	return nil
}
