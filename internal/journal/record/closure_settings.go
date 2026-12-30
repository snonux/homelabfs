package record

import "crypto/sha256"

// What an authority says of the settings that its history was made with (task ad5, T7;
// docs/spec/Takeover/18-building-the-controller.md, "The view of a successor"). It stands in
// ManifestSHA256, the digest of the closure's manifest, which was zero in every first
// authority before. So no byte of an authority that exists changes, each slot binds the
// setting through the authority's hash, and B and C have it on disk before the first write.
//
// The manifest is one fixed text for each setting. Any other digest, also zero, says nothing.

func settingsManifest(namelessEnd bool) Hash {
	text := "HOMELABFS-CLOSURE-SETTINGS/1\x00all_origin_nameless_end=false\n"
	if namelessEnd {
		text = "HOMELABFS-CLOSURE-SETTINGS/1\x00all_origin_nameless_end=true\n"
	}
	return sha256.Sum256([]byte(text))
}

var settingsManifests = [2]Hash{settingsManifest(false), settingsManifest(true)}

// SettingsManifest is the ManifestSHA256 of an authority whose history is made with this
// setting of all_origin_nameless_end.
func SettingsManifest(namelessEnd bool) Hash {
	if namelessEnd {
		return settingsManifests[1]
	}
	return settingsManifests[0]
}

// NamelessEnd is the setting of all_origin_nameless_end that a says its history is made
// with. Not known is no "off": whoever repeats writes of a must not guess it.
func (a NormalAuthority) NamelessEnd() (on, known bool) {
	switch a.ManifestSHA256 {
	case settingsManifests[0]:
		return false, true
	case settingsManifests[1]:
		return true, true
	}
	return false, false
}

// KeepsSettings reports whether next says of the settings what old says. A successor that
// says something else, or nothing any more, would have the next recovery repeat the history
// in another way. Of an old one that says nothing it cannot tell.
func KeepsSettings(next, old NormalAuthority) bool {
	_, known := old.NamelessEnd()
	return !known || next.ManifestSHA256 == old.ManifestSHA256
}
