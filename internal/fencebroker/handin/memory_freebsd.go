package handin

import "golang.org/x/sys/unix"

func inMemory(st *unix.Statfs_t) bool { return unix.ByteSliceToString(st.Fstypename[:]) == "tmpfs" }
