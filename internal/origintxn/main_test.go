package origintxn

import (
	"os"
	"runtime/debug"
	"testing"
)

// TestMain lets the heap grow to five times what is live before a collection. The tests
// build thousands of small worlds: with the default of twice, a third of the package's CPU
// time went to the collector. A GOGC of the caller stands.
func TestMain(m *testing.M) {
	if os.Getenv("GOGC") == "" {
		debug.SetGCPercent(400)
	}
	os.Exit(m.Run())
}
