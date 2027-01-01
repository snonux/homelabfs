package inventory

import (
	"io/fs"
	"os"
	"regexp"
	"strconv"
	"strings"
	"testing"
)

// notKept are the marks in the source that no file has beside the streams of a volume that can be taken over.
var notKept = map[string]string{
	"HFSJREC": "journal v1, not of these volumes", "HFSNCAP": "on the wire", "HFSNCTL": "on the wire, and within frames", "HFSNFWD": "on the wire",
	"HFSWIRE": "on the wire", "HFSNFS0": "a verifier of NFS", "HFSNSEAL": "within a stream", "HFSNANCH": "within a stream", "HFSNEXA": "within a stream",
	"HFSNPLA": "the placement handoff, which no command has", "HFSRCVCK": "hashed, never stored", "HFSRTRIM": "hashed, never stored",
	"HFSELPW": "emergency, which the gate refuses", "HFSIDX": "the index of a store", "HFSAPPL": "the applier of a store", "HFSRSV0": "a store",
	"HFSPLOG": "normalpublic, a library", "HFSPUB0": "normalpublic, a library", "HFS2OBJ": "emergency", "HFS2PTR": "emergency",
	"HFSFNC1": "the broker, on the host", "HFSFSQ1": "the folder of the questions", "HFSFSQ2": "the same", "HFSFSQ3": "the same", "HFSFGA1": "the same",
	"HFSFOP1": "the broker, on the host", "HFSFGD1": "the same", "HFSFAU1": "the same", "HFSFOR1": "the same", "HFSNREC": "has a case of its own",
}

// A new kind of file needs a line in keptHeads or keptMarks, else --version-gate refuses the healthy disk of a node that has one. So each mark of
// eight bytes in the source is in one of the lists; one that is not gets its line here, with why. It misses a mark in backquotes or put together from
// parts, and a higher version of a mark that is known, but for those with the version in their eighth byte.
func TestEveryMarkIsKnown(t *testing.T) {
	quoted := regexp.MustCompile(`"(HFS[A-Z0-9]{3,5})(?:\\x([0-9a-f]{2}))?[^"]*"`)
	bytewise := regexp.MustCompile(`'H', 'F', 'S'((?:, '[A-Z0-9]')+)`)
	seen := 0
	root := os.DirFS("../..")
	err := fs.WalkDir(root, ".", func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() || !strings.HasSuffix(p, ".go") || strings.HasSuffix(p, "_test.go") || strings.HasPrefix(p, "compat/") || strings.Contains(p, "simtest/") {
			return err
		}
		raw, err := fs.ReadFile(root, p)
		if err != nil {
			return err
		}
		var marks []string
		for _, m := range quoted.FindAllStringSubmatch(string(raw), -1) {
			mark := m[1]
			if v, err := strconv.ParseUint(m[2], 16, 8); err == nil && v != 0 && len(mark) == 7 {
				mark += string([]byte{byte(v)})
			}
			marks = append(marks, mark)
		}
		for _, m := range bytewise.FindAllStringSubmatch(string(raw), -1) {
			marks = append(marks, "HFS"+strings.NewReplacer(", '", "", "'", "").Replace(m[1]))
		}
		for _, mark := range marks {
			seen++
			_, head := keptHeads[(mark + "\x00")[:min(8, len(mark)+1)]]
			_, versioned := keptMarks[mark[:min(7, len(mark))]]
			if of, ok := keptMarks[mark[:min(7, len(mark))]]; ok && len(mark) == 8 && (mark[7] < of[0] || mark[7] > of[1]) {
				t.Errorf("%s: version %d of %s is in no list", p, mark[7], mark[:7])
			}
			if _, other := notKept[mark]; !head && !versioned && !other && notKept[mark[:min(7, len(mark))]] == "" {
				t.Errorf("%s: the mark %s is in no list", p, mark)
			}
		}
		return nil
	})
	if err != nil || seen < 40 {
		t.Fatalf("%d marks: %v", seen, err)
	}
}
