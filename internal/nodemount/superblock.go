//go:build linux

package nodemount

import (
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"net/netip"
	"os"
	"strconv"
	"strings"
)

// superblock is one row of /proc/fs/nfsfs/volumes. After the last umount the
// kernel keeps an NFS superblock while pages of it are still to be written, so
// "umount succeeded and nothing is mounted" does not mean that the guest sends
// no more WRITEs. The row goes when the superblock does.
type superblock struct {
	server netip.Addr
	port   uint16
}

func readSuperblocks() ([]superblock, error) {
	raw, err := os.ReadFile("/proc/fs/nfsfs/volumes")
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil // the NFS client is not loaded: it has no superblocks
	}
	if err != nil {
		return nil, err
	}
	return parseSuperblocks(string(raw))
}

func parseSuperblocks(raw string) ([]superblock, error) {
	lines := strings.Split(strings.TrimRight(raw, "\n"), "\n")
	if f := strings.Fields(lines[0]); len(f) < 3 || f[1] != "SERVER" || f[2] != "PORT" {
		return nil, fmt.Errorf("unknown header %q in nfsfs/volumes", lines[0])
	}
	var out []superblock
	for _, line := range lines[1:] {
		f := strings.Fields(line)
		if len(f) < 4 {
			return nil, fmt.Errorf("malformed nfsfs/volumes line %q", line)
		}
		b, err := hex.DecodeString(f[1])
		server, ok := netip.AddrFromSlice(b)
		port, perr := strconv.ParseUint(f[2], 16, 16)
		if err != nil || !ok || perr != nil {
			return nil, fmt.Errorf("malformed nfsfs/volumes line %q", line)
		}
		out = append(out, superblock{server, uint16(port)})
	}
	return out, nil
}
