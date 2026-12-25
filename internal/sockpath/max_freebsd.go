//go:build freebsd

package sockpath

// Max is the longest path in bytes: sun_path has 104, one of them for the NUL.
const Max = 103
