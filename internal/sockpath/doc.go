// Package sockpath knows how long the path of a unix socket may be (task il5).
//
// The kernel copies the path into sockaddr_un.sun_path and refuses one that
// does not fit, and Go answers "bind: invalid argument" without a length. What
// counts is the string that bind or connect gets, byte for byte: a relative
// path counts as written, not as resolved against the working directory, and a
// symbolic link counts with its own name, not with the name of its target. So
// Check resolves nothing and reads no disk.
//
// Every place of this repository that binds or dials a unix socket is listed
// in sites_test.go, which fails for a new one.
package sockpath

import "fmt"

// Check refuses a socket path that bind and connect would refuse for its
// length. key names the setting that the path comes from.
func Check(key, path string) error {
	if len(path) <= Max {
		return nil
	}
	return fmt.Errorf("%s: the unix socket path %q is too long: %d bytes, the limit on this system is %d", key, path, len(path), Max)
}
