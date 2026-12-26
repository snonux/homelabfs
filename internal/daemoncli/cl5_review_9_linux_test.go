package daemoncli

import (
	"os"
	"path/filepath"
	"testing"
)

// X2. The stop came between the write of a frame and its sync. The frame is whole, nobody confirmed it, and the note
// names it. Then the power goes, and the disk has the note and not the frame: a healthy disk that its own note takes out
// for good. The image is copied while the file system is mounted, so it has what was synced.
func TestRcl9X2_TheNoteNamesAFrameThatWasNotSynced(t *testing.T) {
	for _, kind := range []string{"ext4", "btrfs"} {
		t.Run(kind, func(t *testing.T) {
			image, dir := rcl8Image(t, kind, rcl8Kinds[kind]...)
			control := filepath.Join(dir, "control")
			root := filepath.Join(control, "normal-journal")
			cl5Must(t, os.MkdirAll(root, 0o700))
			last := rcl9Unsynced(t, root)
			if whole, err := wholeFrame(last, 2); !whole {
				t.Fatalf("frame 2 is not whole: %v", err)
			}
			cl5Must(t, noteEnds(control))
			after := filepath.Join(t.TempDir(), "after")
			rcl8Run(t, "cp", image, after)
			rcl8Run(t, "umount", dir)
			control = filepath.Join(rcl8Mount(t, after), "control")
			if trace, err := cl5EndsLook(t, control, true); trace || err != nil {
				t.Errorf("no confirmed frame was lost: trace %v, %v", trace, err)
			}
		})
	}
}

// X2 and the note itself on a file system that this machine does not have, with the journal as a dataset of its own:
// HFS_RCL9_ROOT is the control directory. HFS_RCL9_DO=unsynced leaves a frame that the stop caught before its sync, note
// writes the note, and compare says what a start says.
func TestRcl9OnAnotherFileSystem(t *testing.T) {
	control := os.Getenv("HFS_RCL9_ROOT")
	switch os.Getenv("HFS_RCL9_DO") {
	case "unsynced":
		rcl9Unsynced(t, filepath.Join(control, "normal-journal"))
	case "note":
		cl5Must(t, noteEnds(control))
	case "compare":
		says, err := shorterThanNoted(control)
		t.Logf("says: %q %v", says, err)
	default:
		t.Skip("HFS_RCL9_DO is not set")
	}
}
