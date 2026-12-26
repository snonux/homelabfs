package segment

import (
	"slices"
	"strings"
	"testing"
)

// An earlier mkdir may have succeeded without a successful sync of its parent.
// On reuse, check that every name is synced in order before returning success.
func TestExistingEvidenceParents(t *testing.T) {
	stream := originFixture().Stream
	for dir, refusal := range map[string]error{
		TornEvidenceDirectory(stream):   ErrTornRefused,
		SuffixEvidenceDirectory(stream): ErrSuffixRefused,
	} {
		t.Run(strings.Split(dir, "/")[1], func(t *testing.T) {
			disk := keepAll(t)
			mkdirAll(t, disk, dir)
			parts := strings.Split(dir, "/")
			var want []string
			for i := 1; i < len(parts); i++ {
				parent := strings.Join(parts[:i], "/")
				want = append(want, "syncdir "+parent)
				fail := &failDirSync{Backend: disk, armed: true, after: parent}
				var calls []string
				err := mkdirPrivate(t.Context(), recordingBackend{fail, &calls}, dir, refusal)
				if err == nil || fail.armed || !slices.Equal(calls, want) {
					t.Fatalf("failed sync of %s: %v, got %v, want %v", parent, err, calls, want)
				}
			}
			var calls []string
			if err := mkdirPrivate(t.Context(), recordingBackend{disk, &calls}, dir, refusal); err != nil {
				t.Fatal(err)
			}
			if !slices.Equal(calls, want) {
				t.Fatalf("on reuse got %v, want %v", calls, want)
			}
		})
	}
}
