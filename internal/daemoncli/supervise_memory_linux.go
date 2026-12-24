package daemoncli

import (
	"fmt"
	"os"
	"strconv"
	"strings"
)

// ownMemoryScore is a variable because few test machines may lower the real one.
var ownMemoryScore = "/proc/self/oom_score_adj"

// normalMemory takes the supervisor's protection from the out-of-memory killer (the unit's
// OOMScoreAdjust) off its daemon, which inherits it. Otherwise the kernel would spare the
// process that uses the memory and take a neighbour. An unprotected supervisor changes nothing.
func normalMemory(pid int) error {
	raw, err := os.ReadFile(ownMemoryScore)
	if err != nil {
		return err
	}
	if own, err := strconv.Atoi(strings.TrimSpace(string(raw))); err != nil || own >= 0 {
		return err
	}
	return os.WriteFile(fmt.Sprintf("/proc/%d/oom_score_adj", pid), []byte("0"), 0)
}
