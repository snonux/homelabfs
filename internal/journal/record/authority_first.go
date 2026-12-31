package record

import (
	"crypto/sha256"
	"slices"
)

// FirstAuthority says whether a is the first authority of its volumes, by its manifest version and their epochs: a takeover raises them.
func FirstAuthority(a NormalAuthority) bool {
	return a.ManifestVersion == 1 && !slices.ContainsFunc(a.Volumes, func(v NormalVolume) bool { return v.Epoch != 1 })
}

// RestoredAuthority says whether a is the first authority of a new recovery generation, which begins with the files of a snapshot set
// (docs/design/Rollback-in-the-daemon.md). Its epochs are above those of the authorities that the rollback ended. A takeover keeps the generation
// and the manifest version, but it always makes another configuration, so nothing that comes behind a restored authority looks like one.
func RestoredAuthority(a NormalAuthority) bool {
	return a.ManifestVersion == 1 && len(a.Volumes) > 0 && !slices.ContainsFunc(a.Volumes, func(v NormalVolume) bool {
		return v.Epoch <= 1 || v.Generation != a.RecoveryGeneration || v.Configuration != RestoredConfiguration(v.Volume, v.Generation)
	})
}

// RestoredConfiguration is the configuration of a volume under the authority that begins the recovery generation with a snapshot set.
func RestoredConfiguration(volume, generation UUID) (id UUID) {
	h := sha256.New()
	_, _ = h.Write([]byte("HOMELABFS-RESTORED-CONFIGURATION/1\x00"))
	_, _ = h.Write(volume[:])
	_, _ = h.Write(generation[:])
	copy(id[:], h.Sum(nil))
	id[6], id[8] = id[6]&0x0f|0x80, id[8]&0x3f|0x80 // UUID version 8, variant 1
	return id
}

// TakenOver says whether a takeover made a. Then the node that is no member of its pair was given up, and the partner takes the clients. Under a
// first authority and under a restored one that is C.
func TakenOver(a NormalAuthority) bool { return !FirstAuthority(a) && !RestoredAuthority(a) }
