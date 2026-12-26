//go:build race

package fsservice

// powerStep is how many changes lie between two cuts of TestPowerCutAtEachChangeOfAStart. Its variants
// begin at different ones, and a run without the race detector takes each change.
const powerStep = 7
