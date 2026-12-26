package daemoncli

import "testing"

func TestOrderedPortRequiresStaticAuthority(t *testing.T) {
	opts := serveOptions{restartPort: 17801}
	c := Config{AllOriginPort: 17802, AllOriginReadiness: true, AllOriginAdmin: true}
	if err := checkRestartPort(c, opts); err != nil {
		t.Fatal(err)
	}
	for _, restart := range []bool{false, true} {
		opts.restart = restart
		for _, transition := range []bool{false, true} {
			bad := c
			bad.AllOriginTransition, bad.AllOriginAcceptLoss = transition, !transition
			if checkRestartPort(bad, opts) == nil {
				t.Errorf("restart %t admitted transition %t accept loss %t", restart, transition, !transition)
			}
		}
	}
}
