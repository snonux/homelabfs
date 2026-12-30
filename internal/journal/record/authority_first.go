package record

import "slices"

// FirstAuthority says whether a is the first authority of its volumes, by its manifest version and their epochs: a takeover raises them.
func FirstAuthority(a NormalAuthority) bool {
	return a.ManifestVersion == 1 && !slices.ContainsFunc(a.Volumes, func(v NormalVolume) bool { return v.Epoch != 1 })
}
