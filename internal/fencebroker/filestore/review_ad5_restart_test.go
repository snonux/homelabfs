package filestore

import (
	"slices"
	"testing"
)

// Attacks of the review of ad5 (docs/reviews/REVIEW-ad5-restart.md) on "two pools on two disks": the full lines that zpool list prints with
// more columns, headings of each class, the states of a vdev, and names that are no plain disk.
func TestReviewRestartZpoolLinesThatAreNotUnderstoodAreErrors(t *testing.T) {
	t.Parallel()
	for name, text := range map[string]string{
		"log heading with dashes": "p\n\t/dev/ada0p4\nlogs\t-\t-\n\t/dev/da1p1\n",
		"special":                 "p\n\t/dev/ada0p4\nspecial\n\tmirror-1\n\t/dev/da1p1\n",
		"dedup":                   "p\n\t/dev/ada0p4\ndedup\n\t/dev/da1p1\n",
		"spare":                   "p\n\t/dev/ada0p4\nspare\n\t/dev/da1p1\n",
		"heading behind a tab":    "p\n\t/dev/ada0p4\n\tlogs\n\t/dev/da1p1\n",
		"spare in use":            "p\n\tmirror-0\n\tspare-0\n\t/dev/ada0p4\n\t/dev/ada1p4\n",
		"replacing":               "p\n\treplacing-1\n\t/dev/ada0p4\n\t/dev/ada1p4\n",
		"removed top vdev":        "p\n\tindirect-0\n\t/dev/ada1p4\n",
		"draid":                   "p\n\tdraid1:2d:4c:1s-0\n\t/dev/ada0p4\n",
		"missing disk":            "p\n\tmirror-0\n\t/dev/ada0p4\n\t9223372036854775808\n",
		"an empty line":           "p\n\n\t/dev/ada0p4\n",
		"two pools":               "p\n\t/dev/ada0p4\np2\n\t/dev/da1\n",
	} {
		if got, err := parseDevices("p", text); err == nil {
			t.Errorf("%s: %q", name, got)
		}
	}
	for _, d := range []string{"/dev/ada0p4\t1G", "/dev/ada0p4 (was /dev/ada1)", "/dev/ada0p4.eli.nop", "/dev/multipath/x", "/dev/mirror/gm0", "/dev/diskid/DISK-1", "/dev/gptid/x",
		"/dev/label/x", "/dev/zvol/tank/x", "/dev/vtbd0", "/dev/ada", "/dev/ada0p", "/dev/../dev/ada0", "/dev/raid/r0", "/dev/nvme0ns1", "/dev/ada0\n"} {
		if diskPattern.MatchString(d) {
			t.Errorf("%q counts as a disk", d)
		}
	}
}

// Known gap: two names of one device pass. It is so with two paths to one disk, two LUNs or a RAID card's two volumes on one set of disks, two
// namespaces of one NVMe stick, and a LUN that this very host exports from the first pool. Turn it round if the check asks for more, such as the ident of each disk.
func TestReviewRestartKnownGapTwoNamesOfOneDevice(t *testing.T) {
	t.Parallel()
	i := installed(t)
	i.devices = map[string][]string{"zroot": {"/dev/da0p1", "/dev/nda0"}, "zdata": {"/dev/da4p2", "/dev/nda1"}}
	if got := i.failed(); !slices.Equal(got, nil) {
		t.Fatal("it is seen now:", got)
	}
}
