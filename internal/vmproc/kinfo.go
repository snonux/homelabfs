package vmproc

import (
	"bytes"
	"encoding/binary"
	"fmt"
	"time"
)

// FreeBSD's struct kinfo_proc on amd64 (sys/user.h). The kernel keeps its size and
// layout number, and both are checked; internal/fuseadapter reads the same one.
const (
	kinfoSize  = 1088
	kinfoPID   = 72
	kinfoUID   = 168
	kinfoRUID  = 172
	kinfoSVUID = 176
	kinfoStart = 336 // struct timeval
	kinfoStat  = 388
	kinfoComm  = 447
	commSize   = 20

	statZombie = 5 // SZOMB
)

// decodeTable reads what kern.proc.proc returns. boottime is kern.boottime while it
// was read: the kernel adds it to the start, so that a clock that is set moves both.
func decodeTable(raw []byte, boottime time.Duration) ([]process, error) {
	if len(raw) == 0 || len(raw)%kinfoSize != 0 {
		return nil, fmt.Errorf("process table of %d bytes", len(raw))
	}
	all := make([]process, 0, len(raw)/kinfoSize)
	for ; len(raw) > 0; raw = raw[kinfoSize:] {
		u32 := func(at int) uint32 { return binary.LittleEndian.Uint32(raw[at:]) }
		if u32(0) != kinfoSize || u32(4) != 0 {
			return nil, fmt.Errorf("process entry of size %d, layout %d", u32(0), u32(4))
		}
		start, err := decodeTimeval(raw[kinfoStart : kinfoStart+16])
		if err != nil {
			return nil, err
		}
		comm, _, ok := bytes.Cut(raw[kinfoComm:kinfoComm+commSize], []byte{0})
		if !ok || int32(u32(kinfoPID)) < 0 {
			return nil, fmt.Errorf("process entry of PID %d", int32(u32(kinfoPID)))
		}
		all = append(all, process{pid: int(u32(kinfoPID)), started: start - boottime, uid: u32(kinfoUID), ruid: u32(kinfoRUID), sid: u32(kinfoSVUID),
			zombie: raw[kinfoStat] == statZombie, comm: string(comm)})
	}
	return all, nil
}

func decodeTimeval(raw []byte) (time.Duration, error) {
	if len(raw) != 16 {
		return 0, fmt.Errorf("time of %d bytes", len(raw))
	}
	sec, usec := int64(binary.LittleEndian.Uint64(raw)), int64(binary.LittleEndian.Uint64(raw[8:]))
	if sec < 0 || sec > 1<<33 || usec < 0 || usec >= 1e6 {
		return 0, fmt.Errorf("time %d.%06d", sec, usec)
	}
	return time.Duration(sec)*time.Second + time.Duration(usec)*time.Microsecond, nil
}
