//go:build !linux

package daemoncli

// normalMemory has nothing to do: FreeBSD's protect(1) without -i protects one process and
// not its children.
func normalMemory(int) error { return nil }
