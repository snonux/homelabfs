package handin

import "golang.org/x/sys/unix"

func inMemory(st *unix.Statfs_t) bool { return int64(st.Type) == unix.TMPFS_MAGIC }
