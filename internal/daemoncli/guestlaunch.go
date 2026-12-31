package daemoncli

// The launch of the guest, from the firmware into the file that the daemon reads (task mb5; docs/spec/Takeover/11-broker-process.md,
// "How a guest learns its launch"). The rc service homelabfs_launch gives the command at each boot, before any daemon.

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"

	"golang.org/x/sys/unix"

	"git.buetow.org/homelabfs/internal/fencebroker/handin"
	"git.buetow.org/homelabfs/internal/recovery/exclusion"
)

const guestLaunchHelp = `usage: homelabfs guest-launch --out FILE

Writes FILE, the all_origin_takeover_guest_launch of the daemons in this guest: which launch of which guest this is.
hfs-fence launch on the host puts that into the firmware of the machine that it starts. Give it as root at each boot of the guest, before
a daemon starts. The directory of FILE has to be root's, writable by nobody else, on a tmpfs, so that no boot finds the file of an earlier one.

If the firmware says nothing, as after a start by hand on the host, FILE is removed and the command fails. A daemon does not start then.
`

func runGuestLaunch(_ context.Context, args []string, output, stderr io.Writer) error {
	f := flag.NewFlagSet("guest-launch", flag.ContinueOnError)
	f.SetOutput(stderr)
	f.Usage = func() { _, _ = io.WriteString(stderr, guestLaunchHelp) }
	out := f.String("out", "", "")
	if err := f.Parse(args); err != nil {
		return err
	}
	if !filepath.IsAbs(*out) || filepath.Clean(*out) != *out || f.NArg() != 0 {
		return errors.New("guest-launch requires --out FILE, an absolute and clean path, and no positional arguments")
	}
	memory, err := os.Open("/dev/mem")
	if err != nil {
		return err
	}
	defer func() { _ = memory.Close() }() // it was only read
	return guestLaunch{memory: memory, volatile: handin.EmptiedByBoot}.write(*out, output)
}

type guestLaunch struct {
	memory   io.ReaderAt
	volatile func(dir string) error
}

func (g guestLaunch) write(out string, say io.Writer) error {
	dir := filepath.Dir(out)
	var st unix.Stat_t
	if err := unix.Lstat(dir, &st); err != nil {
		return fmt.Errorf("%s: %w", dir, err)
	}
	if st.Mode&unix.S_IFMT != unix.S_IFDIR || int(st.Uid) != os.Geteuid() || st.Mode&0o022 != 0 {
		return fmt.Errorf("%s has to be a directory of who gives this command, writable by nobody else", dir)
	}
	if err := g.volatile(dir); err != nil {
		return err
	}
	t, err := handin.Read(g.memory)
	var raw []byte
	if err == nil {
		raw, err = exclusion.EncodeGuest(t)
	}
	if err == nil {
		err = replaceFile(out, raw)
	}
	if err != nil { // what lies there could be of another launch, if a person put it there
		if gone := os.Remove(out); gone != nil && !errors.Is(gone, os.ErrNotExist) {
			err = errors.Join(err, gone)
		}
		return err
	}
	_, err = fmt.Fprintf(say, "guest %v of node %v is in launch %v, incarnation %v\n", t.VM, t.Launch.Node, t.Launch.Launch, t.Launch.Incarnation)
	return err
}

// replaceFile lets nobody see a half file. Nothing is synced: a boot empties the file system.
func replaceFile(name string, raw []byte) error {
	f, err := os.CreateTemp(filepath.Dir(name), ".new-")
	if err != nil {
		return err
	}
	_, err = f.Write(raw)
	// The daemon has a user of its own, and there is no secret in it.
	if err = errors.Join(err, f.Chmod(0o444), f.Close()); err == nil {
		err = os.Rename(f.Name(), name)
	}
	if err != nil {
		return errors.Join(err, os.Remove(f.Name()))
	}
	return nil
}
