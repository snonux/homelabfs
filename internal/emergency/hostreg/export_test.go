package hostreg

import (
	"context"
	"time"
)

// SetWitnessHook installs the WriteWitness step hook for an external test
// and returns the function that removes it.
func SetWitnessHook(f func(step string) error) (restore func()) {
	witnessHook = f
	return func() { witnessHook = nil }
}

// Looks is StillNormal over another look.
func Looks(wait time.Duration, look func(context.Context) error) func() error {
	return (&looks{wait: wait, free: make(chan struct{}, 1), look: look}).now
}
