package csihost

import "git.buetow.org/homelabfs/internal/csirecord"

// marked reads the mark from the disk, not from the running store.
func (h *host) marked() bool {
	h.t.Helper()
	stages, err := csirecord.ReadStages(h.t.Context(), h.disk)
	if err != nil || len(stages) != 1 {
		h.t.Fatal(stages, err)
	}
	return stages[0].Refused
}
