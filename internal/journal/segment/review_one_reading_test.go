package segment

import (
	"context"
	"testing"
)

// reviewOneReading requires of ReadVerified what OpenReader and Next said.
func reviewOneReading(t *testing.T, line string, c *reviewStream, s Stream, o RecoveryOptions, two string) {
	t.Helper()
	b := c.put(t, s)
	var entries []Entry
	err := ReadVerified(context.Background(), b, s, o, s.position(1), func(e Entry) error { entries = append(entries, e); return nil })
	if one := outcome(t, b, s, err, entries); one != two {
		t.Errorf("%s\none reading: %s", line, one)
	}
}
