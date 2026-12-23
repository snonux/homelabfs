package powercut

// Verdicts.
const (
	Pass         = "PASS"
	Fail         = "FAIL"
	Inconclusive = "INCONCLUSIVE"
)

// Verdict is the judgement of one question with its reasons.
type Verdict struct {
	Name    string   `json:"name"`
	Verdict string   `json:"verdict"`
	Why     []string `json:"why"`
}

// JudgeCuts judges the cut rounds.
func JudgeCuts(rounds []RoundEvidence, trim bool) []Verdict { return nil }
