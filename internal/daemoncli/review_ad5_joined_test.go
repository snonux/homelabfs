package daemoncli

// Attacks of the review of how ad5 was joined with main (docs/reviews/REVIEW-ad5-lost-a.md, "The join with main").

import (
	"encoding/json"
	"maps"
	"os"
	"strconv"
	"strings"
	"testing"

	"git.buetow.org/homelabfs/internal/journal/record"
)

func reviewJoinedNode(i int, ordered bool, c Config) firstNode {
	t := firstTermsOf(c)
	x := firstNode{firstIdentity: firstIdentity{Version: firstFormat(ordered, 3), Cluster: uuidN(1).String(), Revision: 1, Registry: strings.Repeat("0", 64), Volume: uuidN(7).String(), Promise: uuidN(11).String(), Port: 1,
		NFSLab: t.nfsLab, Large: t.large, Retires: t.retires, Ends: t.namelessEnd, Node: uuidN(byte(20 + i)).String(), Incarnation: uuidN(byte(30 + i)).String()}, labPartner: t.labPartner, takeover: t.takeover, gate: t.gate}
	if ordered {
		x.formation = uuidN(101).String()
	}
	return x
}

// Every setting that both sides brought comes back from the file as it went in, and one node that differs in only that one is
// refused, whichever of the three it is and whichever way it differs.
func TestReviewJoinedEachSettingOfEachFormat(t *testing.T) {
	dir := freshFormationDir(t)
	n := 0
	write := func(x firstNode) string {
		n++
		name := dir + "/id" + strconv.Itoa(n)
		if err := writeNewJSON(t.Context(), name, x.file()); err != nil {
			t.Fatal(err)
		}
		return name
	}
	both := map[string]func(*Config, bool){
		"all_origin_nfs_lab":       func(c *Config, on bool) { c.AllOriginNFSLab = on },
		"all_origin_nfs_lab_large": func(c *Config, on bool) { c.AllOriginNFSLabLarge = on },
		"all_origin_retirement":    func(c *Config, on bool) { c.AllOriginRetirement = on },
		"all_origin_nameless_end":  func(c *Config, on bool) { c.AllOriginNamelessEnd = on },
	}
	format2 := maps.Clone(both)
	format2["all_origin_takeover"] = func(c *Config, on bool) { c.AllOriginTakeover = on }
	format2["all_origin_nfs_lab_partner"] = func(c *Config, on bool) { c.AllOriginNFSLabPartner = on }
	format2["all_origin_etcd_gate"] = func(c *Config, on bool) { c.AllOriginEtcdGate = on }
	for ordered, settings := range map[bool]map[string]func(*Config, bool){false: both, true: format2} {
		for key, set := range settings {
			for _, on := range []bool{false, true} {
				for differs := range 3 {
					var names [3]string
					for i := range names {
						var c Config
						set(&c, on != (i == differs))
						x := reviewJoinedNode(i, ordered, c)
						names[i] = write(x)
						back, err := readFirstIdentity(names[i], ordered, 3)
						if err != nil || back != x {
							t.Fatalf("%s, ordered %t: %+v came back as %+v, %v", key, ordered, x, back, err)
						}
					}
					if _, err := identifiedAuthority(names[:], ordered, spareNode{}); err == nil || !strings.Contains(err.Error(), key) {
						t.Errorf("%s, ordered %t: node %d differs: %v", key, ordered, differs, err)
					}
				}
			}
		}
	}
}

// A file of another build or of the other format is refused, and never read as one with settings that are off. Each field alone: one
// that is missing, null, or has a name in other letters, which encoding/json by itself would take.
func TestReviewJoinedAFileOfAnotherBuild(t *testing.T) {
	dir := freshFormationDir(t)
	n := 0
	put := func(fields map[string]any) string {
		n++
		raw, err := json.Marshal(fields)
		if err != nil {
			t.Fatal(err)
		}
		name := dir + "/f" + strconv.Itoa(n)
		if err := os.WriteFile(name, raw, 0o600); err != nil {
			t.Fatal(err)
		}
		return name
	}
	for _, ordered := range []bool{false, true} {
		c := Config{AllOriginNamelessEnd: true, AllOriginRetirement: true, AllOriginTakeover: ordered}
		raw, err := json.Marshal(reviewJoinedNode(0, ordered, c).file())
		if err != nil {
			t.Fatal(err)
		}
		var whole map[string]any
		if err := json.Unmarshal(raw, &whole); err != nil {
			t.Fatal(err)
		}
		if _, err := readFirstIdentity(put(whole), ordered, 3); err != nil {
			t.Fatal(err)
		}
		if _, err := readFirstIdentity(put(whole), !ordered, 3); err == nil {
			t.Errorf("ordered %t: the other format is taken", ordered)
		}
		for key, value := range whole {
			without := maps.Clone(whole)
			delete(without, key)
			null := maps.Clone(whole)
			null[key] = nil
			letters := maps.Clone(without)
			letters[strings.ToUpper(key)] = value
			beside := maps.Clone(whole)
			beside[strings.ToUpper(key)] = false
			for what, f := range map[string]map[string]any{"missing": without, "null": null, "in capitals": letters, "twice": beside} {
				if x, err := readFirstIdentity(put(f), ordered, 3); err == nil {
					t.Errorf("ordered %t, %s %s: read as %+v", ordered, key, what, x)
				}
			}
		}
		// The number of the other format over the fields of this one.
		other := maps.Clone(whole)
		other["format_version"] = firstFormat(!ordered, 3)
		if x, err := readFirstIdentity(put(other), !ordered, 3); err == nil {
			t.Errorf("ordered %t: with the number of the other format it is %+v", ordered, x)
		}
	}
}

// Both ways to an authority say the same setting: from the configs of one host and from the files of three.
func TestReviewJoinedBothWaysSayTheSetting(t *testing.T) {
	dir := freshFormationDir(t)
	for _, ordered := range []bool{false, true} {
		for _, on := range []bool{false, true} {
			var names [3]string
			for i := range names {
				names[i] = dir + "/w" + strconv.FormatBool(ordered) + strconv.FormatBool(on) + strconv.Itoa(i)
				if err := writeNewJSON(t.Context(), names[i], reviewJoinedNode(i, ordered, Config{AllOriginNamelessEnd: on, AllOriginRetirement: true}).file()); err != nil {
					t.Fatal(err)
				}
			}
			a, err := identifiedAuthority(names[:], ordered, spareNode{})
			if err != nil {
				t.Fatal(err)
			}
			if says, known := a.NamelessEnd(); !known || says != on || a.ManifestSHA256 != record.SettingsManifest(on) {
				t.Errorf("ordered %t: the nodes have %t, and the authority says %t, %t", ordered, on, says, known)
			}
		}
	}
}
