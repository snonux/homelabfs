package takeover

// What somebody saw activated, held against etcd (task ad5, T12; docs/spec/Takeover/19-the-successor.md, "The kept activation").

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"slices"

	"git.buetow.org/homelabfs/internal/coord"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/recovery/transition"
)

// Lost is why etcd, which has the activation x at that revision, does not go with the one that somebody saw there; empty if it is the
// same, or one that a later takeover put in its place. Revision 0 is not compared.
func Lost(saw record.SeenActivation, x coord.Activation, revision int64) string {
	authority := hex.EncodeToString(saw.Authority[:])
	switch {
	case x.Attempt == saw.Attempt && (x.Authority != authority || x.Manifest != hex.EncodeToString(saw.Manifest[:]) || revision != 0 && uint64(revision) != saw.Revision):
		return fmt.Sprintf("attempt %s activated authority %s at revision %d, and etcd has authority %s of it at revision %d", saw.Attempt, authority, saw.Revision, x.Authority, revision)
	case x.Attempt == saw.Attempt:
		return ""
	case !slices.Contains(x.Lineage, authority) || revision != 0 && uint64(revision) <= saw.Revision:
		return fmt.Sprintf("attempt %s activated authority %s at revision %d, and etcd has neither that nor one behind it", saw.Attempt, authority, saw.Revision)
	}
	return ""
}

// committedBefore holds etcd against every activation that somebody saw there: what each node keeps, and what the log of this node has of
// I4. One that is missing or another one is a set-back copy (finding F1 of the review of T12): the old authority looks active in it, and
// a takeover of that would make a second successor.
func (c *Controller) committedBefore(ctx context.Context, l *lines, s seen, nodes ...Facts) error {
	now := s.etcd.Activation
	for _, f := range nodes {
		if f.Activated == nil {
			continue
		}
		why := "etcd has no activation"
		if now != nil {
			why = Lost(*f.Activated, now.Activation, now.Revision)
		}
		if why != "" {
			l.add(BlockRestored, needsRestored, "node %s keeps the activation that attempt %s made: %s", f.By.Node, f.Activated.Attempt, why)
		}
	}
	made, err := c.cfg.Attempts.Commits(ctx, s.volume())
	if l.damaged(err) {
		return nil
	}
	for _, m := range made {
		if !stands(m, now) {
			l.add(BlockRestored, needsRestored, "the log of this node has authority %x activated by attempt %s at revision %d, and etcd has neither that nor one behind it", m.Authority[:], m.Attempt, m.Revision)
		}
	}
	return err
}

// stands: etcd has that very activation, or one behind it.
func stands(m transition.Commit, now *coord.ActivationRecord) bool {
	if now == nil {
		return false
	}
	if now.Activation.Attempt != m.Attempt {
		return uint64(now.Revision) > m.Revision && slices.Contains(now.Activation.Lineage, hex.EncodeToString(m.Authority[:]))
	}
	raw, err := json.Marshal(now.Activation) // as activation has it
	return err == nil && uint64(now.Revision) == m.Revision && sha256.Sum256(raw) == m.Value
}
