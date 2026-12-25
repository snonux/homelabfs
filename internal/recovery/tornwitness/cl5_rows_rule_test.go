package tornwitness

// cl5IsWitness is the question of the repair to a disk of another node. Until the cure of
// REVIEW-cl5.md, P1, it is what the plan of 2cfe3723 asked.
func cl5IsWitness(r Result) bool {
	return len(r.Marked) == 0 && r.Lost == "" && (r.Noted == 0 || r.Younger != nil)
}
