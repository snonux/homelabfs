package logicalview

// VersionsHeld counts the versions that the store can still reach: those in its list, and those
// in the array behind it.
func (s *Store) VersionsHeld() (listed, behind int) {
	for i, v := range s.versions[:cap(s.versions)] {
		if v != nil && i < len(s.versions) {
			listed++
		} else if v != nil {
			behind++
		}
	}
	return listed, behind
}
