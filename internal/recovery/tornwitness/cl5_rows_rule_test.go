package tornwitness

// cl5IsWitness is the question of the repair to a disk of another node, the rule that the
// plan of journal-repair-tail uses.
func cl5IsWitness(r Result) bool { return r.Unproved() == "" }
