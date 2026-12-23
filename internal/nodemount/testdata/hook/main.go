//go:build linux

// This program is no test, so the hook must stop it.
package main

import "git.buetow.org/homelabfs/internal/nodemount"

func main() { nodemount.PrivateNamespaceForTest(true) }
