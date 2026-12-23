package normalnode

import (
	"fmt"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/sim"
)

// nextSession is the ID that memNet.open gives the next session.
func (c *clientWorld) nextSession() fsapi.UUID {
	return sim.UUID(c.seed, fmt.Sprintf("session/%d", c.sessions+1))
}
