package nodemount

import (
	"slices"
	"testing"
)

func TestMountsAtListsEveryMountOfAStack(t *testing.T) {
	const table = "22 1 8:1 / / rw shared:1 - xfs /dev/a rw\n" +
		"23 22 0:52 / /mnt/x rw,nosuid - nfs 192.0.2.1:/ rw,vers=3\n" +
		"24 23 0:53 /sub /mnt/x ro - tmpfs a\\040b rw\n" +
		"25 22 0:54 / /mnt/x\\040y rw - tmpfs x rw\n" +
		"26 22 0:55 / /mnt/x/y rw - tmpfs x\ry rw\n"
	got, err := MountsAt(table, "/mnt/x")
	if err != nil || len(got) != 2 || got[0].ID != 23 || got[0].Type != "nfs" || !slices.Equal(got[0].Options, []string{"rw", "nosuid"}) || !slices.Equal(got[0].SuperOptions, []string{"rw", "vers=3"}) ||
		got[1].Source != "a b" || got[1].Root != "/sub" || got[1].Device != "0:53" {
		t.Fatalf("%+v, %v", got, err)
	}
	if got, err := MountsAt(table, "/mnt"); err != nil || len(got) != 0 {
		t.Fatalf("%+v, %v", got, err)
	}
	if _, err := MountsAt(table+"27 22 0:5", "/mnt/x"); err == nil {
		t.Error("a cut line was accepted")
	}
}
