//go:build !linux && !freebsd

package sockpath

// Max is the smallest limit of the systems the daemon is built for (FreeBSD's),
// so that no path is promised that a supported system refuses.
const Max = 103
