package count

import (
	"fmt"

	"git.buetow.org/homelabfs/internal/journal/record"
)

// Flag marks a live bucket of a registered closure with flag bits, for a
// defect only the caller sees (its wall clock stepped back, say). Every
// window containing the bucket is then INCOMPLETE.
func (c *Counter) Flag(closure record.UUID, bucketID uint64, flags uint8) error {
	cs, ok := c.closures[closure]
	if !ok || flags == 0 || flags > 127 || bucketID == 0 || bucketID+LiveBuckets <= c.newest {
		return fmt.Errorf("%w: flag", ErrInvalid)
	}
	c.Advance(bucketID)
	c.flag(cs, bucketID, flags)
	return nil
}
