package hostreg

// SetWitnessHook installs the WriteWitness step hook for an external test
// and returns the function that removes it.
func SetWitnessHook(f func(step string) error) (restore func()) {
	witnessHook = f
	return func() { witnessHook = nil }
}
