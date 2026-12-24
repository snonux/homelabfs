package guestmount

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

func TestMountsAtSeesAHiddenMount(t *testing.T) {
	const root, good = "22 1 8:1 / / rw - xfs /dev/a rw\n", "40 22 0:52 / /mnt/x/y rw - nfs s:/ rw\n"
	for name, tc := range map[string]struct {
		table  string
		hidden bool
	}{
		"alone":                   {root + good, false},
		"a mount below":           {root + good + "41 40 0:60 / /mnt/x/y/z rw - tmpfs t rw\n", false},
		"a mount beside":          {root + good + "41 22 0:60 / /mnt/x/yy rw - tmpfs t rw\n", false},
		"on a mounted parent":     {root + "30 22 0:60 / /mnt rw - tmpfs t rw\n40 30 0:52 / /mnt/x/y rw - nfs s:/ rw\n", false},
		"over an initial root":    {"1 1 0:2 / / rw - rootfs rootfs rw\n" + root + good, false},
		"later on the parent":     {root + good + "41 22 0:60 / /mnt/x rw - tmpfs t rw\n", true},
		"listed before":           {root + "41 22 0:60 / /mnt/x rw - tmpfs t rw\n" + good, true},
		"later on a grandparent":  {root + good + "41 22 0:60 / /mnt rw - tmpfs t rw\n", true},
		"later on the root":       {root + good + "41 22 0:60 / / rw - tmpfs t rw\n", true},
		"the parent is hidden":    {root + "30 22 0:60 / /mnt/x rw - tmpfs t rw\n40 30 0:52 / /mnt/x/y rw - nfs s:/ rw\n41 22 0:61 / /mnt rw - tmpfs t rw\n", true},
		"stacked over the parent": {root + "30 22 0:60 / /mnt/x rw - tmpfs t rw\n40 30 0:52 / /mnt/x/y rw - nfs s:/ rw\n41 30 0:61 / /mnt/x rw - tmpfs t rw\n", true},
		"no root in the table":    {good, true},
		"two ways to go":          {root + "30 22 0:60 / /mnt/x rw - tmpfs t rw\n31 22 0:61 / /mnt/x rw - tmpfs t rw\n40 30 0:52 / /mnt/x/y rw - nfs s:/ rw\n", true},
		"two roots":               {root + "23 2 8:2 / / rw - xfs /dev/b rw\n" + good, true},
		"a loop":                  {root + "40 41 0:52 / /mnt/x/y rw - nfs s:/ rw\n41 40 0:52 / /mnt/x rw - tmpfs t rw\n", true},
	} {
		got, err := MountsAt(tc.table, "/mnt/x/y")
		if err != nil || len(got) != 1 || got[0].Hidden != tc.hidden {
			t.Errorf("%s: %+v, %v", name, got, err)
		}
	}
	got, err := MountsAt(root+good+"41 40 0:60 / /mnt/x/y rw - tmpfs t rw\n", "/mnt/x/y")
	if err != nil || len(got) != 2 || !got[0].Hidden || got[1].Hidden {
		t.Errorf("a stack: %+v, %v", got, err)
	}
}
