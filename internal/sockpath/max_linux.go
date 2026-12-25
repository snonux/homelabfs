//go:build linux

package sockpath

// Max is the longest path in bytes: sun_path has 108, and a path that is no
// abstract name needs its last byte for the NUL.
const Max = 107
