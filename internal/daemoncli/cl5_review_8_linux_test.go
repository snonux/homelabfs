package daemoncli

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/recovery/tornwitness"
	"git.buetow.org/homelabfs/internal/vfs"
)

// Eighth review of cl5 (REVIEW-cl5-8.md): the change time of born on real file systems. These need loop devices and the
// right to mount, and are skipped without.

func rcl8Run(t *testing.T, name string, args ...string) {
	t.Helper()
	if out, err := exec.Command(name, args...).CombinedOutput(); err != nil { //nolint:gosec // fixed names
		t.Skipf("%s %q: %v %s", name, args, err, out)
	}
}

// rcl8Image is a new file system in a file, mounted, and rcl8Mount mounts such a file.
func rcl8Image(t *testing.T, kind string, args ...string) (image, dir string) {
	t.Helper()
	image = filepath.Join(t.TempDir(), "image")
	cl5Must(t, os.WriteFile(image, nil, 0o600), os.Truncate(image, 128<<20))
	rcl8Run(t, "mkfs."+kind, append(args, image)...)
	return image, rcl8Mount(t, image)
}

func rcl8Mount(t *testing.T, image string) (dir string) {
	t.Helper()
	dir = t.TempDir()
	rcl8Run(t, "mount", "-o", "loop", image, dir)
	t.Cleanup(func() { _ = exec.Command("umount", dir).Run() }) //nolint:gosec // a directory of the test
	return dir
}

// rcl8Fits asks the scan and the node's comparison for the record in root, as checkBirth does.
func rcl8Fits(t *testing.T, root string) string {
	t.Helper()
	d, err := vfs.NewOS(t.Context(), root)
	cl5Must(t, err)
	defer func() { _ = d.Close() }()
	r, err := tornwitness.Scan(t.Context(), d, tornwitness.Question{Stream: record.OriginStream{Cluster: uuidN(1)}, Sequence: 3}, nil)
	cl5Must(t, err)
	changed, err := bornChanged(filepath.Join(root, tornwitness.BirthTree))
	cl5Must(t, err)
	r.FitBirth(uuidN(1), uuidN(2), nil, changed)
	return r.NotBorn()
}

var rcl8Kinds = map[string][]string{"ext4": {"-q", "-F"}, "ext4 with whole seconds": {"-q", "-F", "-I", "128"}, "btrfs": {"-q"}}

func rcl8Kind(name string) string {
	if name == "btrfs" {
		return name
	}
	return "ext4"
}

// The power goes directly behind the record: the image is copied while the file system is mounted, after what giveBirth
// synced and nothing more. The log of the file system is replayed at the mount of the copy, and the time must be the same.
func TestRcl8ThePowerGoesBehindTheRecord(t *testing.T) {
	for name, args := range rcl8Kinds {
		t.Run(name, func(t *testing.T) {
			image, dir := rcl8Image(t, rcl8Kind(name), args...)
			root := filepath.Join(dir, "journal")
			cl5Must(t, os.Mkdir(root, 0o700), syncDirectory(dir), giveBirth(root, uuidN(1), uuidN(2)))
			after := filepath.Join(t.TempDir(), "after")
			rcl8Run(t, "cp", image, after)
			if name == "btrfs" { // the copy has the same UUID
				rcl8Run(t, "umount", dir)
			}
			if says := rcl8Fits(t, filepath.Join(rcl8Mount(t, after), "journal")); says != "" {
				t.Errorf("nothing was lost and nobody changed anything: %s", says)
			}
		})
	}
}

// V1. The disk below the node is set back or copied: the image of a virtual machine, as the lab's guests have, from a
// snapshot of the host or from its replica. Every number and time comes back. Neither the plan nor the spec names it, and
// the guest's own pool has no line about it in its history, where the plan sends the person.
func TestRcl8V1_TheDiskBelowIsSetBack(t *testing.T) {
	image, dir := rcl8Image(t, "ext4", "-q", "-F")
	root := filepath.Join(dir, "journal")
	cl5Must(t, os.Mkdir(root, 0o700), giveBirth(root, uuidN(1), uuidN(2)))
	rcl8Run(t, "umount", dir)
	copied := filepath.Join(t.TempDir(), "copied")
	rcl8Run(t, "cp", image, copied)
	if says := rcl8Fits(t, filepath.Join(rcl8Mount(t, copied), "journal")); says != "" {
		t.Fatalf("a copy of the disk below is told: %s", says)
	}
	t.Log("the record fits on a copy of the disk below")
}

// Guard, S3 on a file system with inodes that keep whole seconds: the record fits there all the same (the spec says that
// it does not), also after the file system was mounted again.
func TestRcl8WholeSeconds(t *testing.T) {
	image, dir := rcl8Image(t, "ext4", "-q", "-F", "-I", "128")
	root := filepath.Join(dir, "journal")
	cl5Must(t, os.Mkdir(root, 0o700), giveBirth(root, uuidN(1), uuidN(2)))
	since, err := filepath.Glob(filepath.Join(root, tornwitness.BirthTree, tornwitness.BirthSince+"*"))
	cl5Must(t, err)
	rcl8Run(t, "umount", dir)
	if says := rcl8Fits(t, filepath.Join(rcl8Mount(t, image), "journal")); says != "" {
		t.Errorf("%s", says)
	}
	t.Logf("%s", filepath.Base(since[0]))
}

// What a person or a program does to the file without a change of owner or mode, on a disk that lost nothing.
func TestRcl8WhatElseMovesTheTime(t *testing.T) {
	for name, do := range map[string]func(root, born string){
		"a backup with tar that puts the read time back": func(root, _ string) {
			rcl8Run(t, "tar", "--atime-preserve=replace", "-cf", filepath.Join(t.TempDir(), "backup.tar"), "-C", root, ".")
		},
		"a hard link made and removed": func(_, born string) {
			cl5Must(t, os.Link(born, born+"-x"), os.Remove(born+"-x"))
		},
	} {
		root := t.TempDir()
		cl5Must(t, giveBirth(root, uuidN(1), uuidN(2)))
		do(root, filepath.Join(root, tornwitness.BirthTree, tornwitness.BirthFile))
		t.Logf("%s: %q", name, rcl8Fits(t, root))
	}
}

// Z1. ZFS writes the log again when a pool is imported after a power cut, and the replay of a rename is a new rename,
// which gives the file the time of the replay (zfs_replay_rename, zfs_link_create). So a power cut within the first
// transaction group, about five seconds, behind the birth record moves the time of born. ext4 and btrfs do not
// (TestRcl8ThePowerGoesBehindTheRecord). Here the rename is done again by hand; REVIEW-cl5-8.md has the run on ZFS.
func TestRcl8Z1_TheLogOfZFSRenamesAgain(t *testing.T) {
	root := t.TempDir()
	cl5Must(t, giveBirth(root, uuidN(1), uuidN(2)))
	born := filepath.Join(root, tornwitness.BirthTree, tornwitness.BirthFile)
	cl5Must(t, os.Rename(born, born+".tmp"), os.Rename(born+".tmp", born))
	// Turned round (task cl5-traces, 2026-12-26): named as a price, not cured. Nothing that a program can ask of
	// ZFS makes the time safe at once: fsync and sync only write the log, which is what is replayed, and a later
	// start cannot tell a replay from a copy made file by file, which also has the number and a new time. So the
	// disk is refused, and the refusal must name this cause to the person. If a cure makes the record fit, this
	// test fails and is turned back.
	says := rcl8Fits(t, root)
	if says == "" {
		t.Fatal("the record fits after the rename was done again: ask for that again, and take Z1 out of the price")
	}
	if !strings.Contains(says, "the power went in the first seconds after the record was made") {
		t.Errorf("the refusal does not name the power cut behind the record: %s", says)
	}
}

// For a file system that this machine does not have: HFS_RCL8_DO=born makes the record in HFS_RCL8_ROOT and ends, and
// HFS_RCL8_DO=fits says whether it counts there.
func TestRcl8OnAnotherFileSystem(t *testing.T) {
	root := os.Getenv("HFS_RCL8_ROOT")
	switch os.Getenv("HFS_RCL8_DO") {
	case "born":
		cl5Must(t, giveBirth(root, uuidN(1), uuidN(2)))
	case "fits":
		t.Logf("fits: %q", rcl8Fits(t, root))
	default:
		t.Skip("HFS_RCL8_DO is not set")
	}
}
