package normalnode

import "git.buetow.org/homelabfs/internal/fsapi"

// LabPosition is what this node knows of its one volume under the installed authority: the
// generation, configuration and epoch that the authority gives it and, as the sequence, the
// newest slot that A named to this node's own client path. That is 0 until A named one, and
// always on A, whose lab mount only passes calls on. It asks nobody and changes nothing.
func (c *Client) LabPosition() (fsapi.Position, error) {
	a, hash, err := c.repl.clientAuthority()
	if err != nil {
		return fsapi.Position{}, err
	}
	v := a.Volumes[0]
	p := fsapi.Position{Volume: v.Volume, Generation: v.Generation, Configuration: v.Configuration, Epoch: v.Epoch}
	if cut := c.newest(hash); cut != nil {
		p.Sequence = cut.Slot.Serial
	}
	return p, nil
}
