//go:build linux

package nodemount

import (
	"testing"

	"git.buetow.org/homelabfs/internal/guestmount"
)

// softOptions are guestmount.FixedOptions but for the end of a call that nobody answers:
// it fails after some seconds instead of waiting without end.
var softOptions = []string{"vers=3", "proto=tcp", "mountproto=tcp", "nolock", "soft", "timeo=30", "retrans=2", "actimeo=1", "lookupcache=positive"}

// testOptions are the mount options of a test in a private mount namespace.
// They are nil in every command, and Open is then what it always was.
var testOptions []string

// PrivateNamespaceForTest lets another package's test open a Manager in a
// private mount namespace, where the mounts end with the test. Such a mount is
// soft, unless the test runs in a disposable VM and wants the real options. The
// result takes it back. It panics outside a test binary.
func PrivateNamespaceForTest(soft bool) (undo func()) {
	if !testing.Testing() {
		panic("nodemount: PrivateNamespaceForTest outside a test")
	}
	testOptions = guestmount.FixedOptions
	if soft {
		testOptions = softOptions
	}
	return func() { testOptions = nil }
}
