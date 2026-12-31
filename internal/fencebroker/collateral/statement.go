package collateral

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"slices"

	"git.buetow.org/homelabfs/internal/cluster"
	"git.buetow.org/homelabfs/internal/fencebroker/codec"
	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
)

// StatementSchema names the document about one guest.
const StatementSchema = "homelabfs.fence-statement/1"

// ErrStatement: what was said about the guests makes no inventory.
var ErrStatement = errors.New("collateral: no inventory from these statements")

// Statement is what was found inside one guest while it ran: "homelabfs fence-statement"
// writes it there, before anything fails. Compose makes the inventory of a run from one of
// each guest, on the host, when the guests may answer nothing any more.
type Statement struct {
	Schema   string `json:"schema"`
	StatedBy string `json:"stated_by"` // the person who answers for what no file shows
	VM       string `json:"vm"`
	// Guest is its entry in the inventory. Name is empty: only the allowlist has it.
	Guest Guest `json:"guest"`
}

// Encode returns the bytes that Compose takes.
func (s Statement) Encode() ([]byte, error) {
	s.Schema = StatementSchema
	for _, l := range []*[]string{&s.Guest.OwnVolumes, &s.Guest.AllOriginVolumes, &s.Guest.EtcdMembers, &s.Guest.Mounts, &s.Guest.Workloads} {
		*l = append([]string{}, *l...) // an empty list is written as []
		slices.Sort(*l)
	}
	if err := s.check(); err != nil {
		return nil, err
	}
	raw, err := json.MarshalIndent(s, "", "  ")
	return append(raw, '\n'), err
}

func (s Statement) check() error {
	switch {
	case s.Schema != StatementSchema:
		return fmt.Errorf("%w: schema %q", ErrStatement, s.Schema)
	case !person.MatchString(s.StatedBy):
		return fmt.Errorf("%w: %q names no person: a short name in lower case", ErrStatement, s.StatedBy)
	case s.Guest.Name != "":
		return fmt.Errorf("%w: it names the guest %q, which only the host does", ErrStatement, s.Guest.Name)
	case !s.Guest.Complete:
		return fmt.Errorf("%w: nobody says that it is complete", ErrStatement)
	}
	seen := map[claim]bool{}
	for _, c := range append(s.Guest.claims(), claim{"VM", s.VM}) {
		if seen[c] {
			return fmt.Errorf("%w: %s %s is in it twice", ErrStatement, c.what, c.id)
		}
		seen[c] = true
		if u, err := fsapi.ParseUUID(c.id); err != nil || !u.Valid() {
			return fmt.Errorf("%w: %s %q is no identity", ErrStatement, c.what, c.id)
		}
	}
	return nil
}

// DecodeStatement takes what Encode makes.
func DecodeStatement(raw []byte) (s Statement, err error) {
	if len(raw) > maxInventory {
		return s, fmt.Errorf("%w: oversized", ErrStatement)
	}
	if err := cluster.DecodeStrict(raw, &s); err != nil {
		return s, fmt.Errorf("%w: %w", ErrStatement, err)
	}
	return s, s.check()
}

// Compose makes the inventory of a run from one statement of each enrolled guest. It holds the
// result to all that the broker asks of it whichever guest is to be stopped, so what it
// returns can only be refused for the request, or for a launch that is over by then.
func Compose(run record.UUID, allowlist, clusterFile []byte, statements ...[]byte) ([]byte, error) {
	allow, err := codec.DecodeAllowlist(allowlist)
	if err != nil {
		return nil, fmt.Errorf("%w: allowlist: %w", ErrStatement, err)
	}
	if !fsapi.UUID(run).Valid() {
		return nil, fmt.Errorf("%w: run %v", ErrStatement, run)
	}
	if len(statements) == 0 {
		return nil, fmt.Errorf("%w: no guest said anything", ErrStatement)
	}
	sum := sha256.Sum256(allowlist)
	v := Inventory{Schema: Schema, Run: text(run), AllowlistSHA256: hex.EncodeToString(sum[:])}
	for i, raw := range statements {
		s, err := DecodeStatement(raw)
		if err != nil {
			return nil, fmt.Errorf("statement %d: %w", i+1, err)
		}
		at := slices.IndexFunc(allow.Targets, func(t codec.EnrolledTarget) bool { return text(t.VM) == s.VM })
		if at < 0 {
			return nil, fmt.Errorf("%w: statement %d is of VM %s, which is not enrolled", ErrStatement, i+1, s.VM)
		}
		if v.StatedBy != "" && v.StatedBy != s.StatedBy {
			return nil, fmt.Errorf("%w: %s and %s stated them: one person answers for all", ErrStatement, v.StatedBy, s.StatedBy)
		}
		v.StatedBy, s.Guest.Name = s.StatedBy, allow.Targets[at].Name
		v.Guests = append(v.Guests, s.Guest)
	}
	slices.SortStableFunc(v.Guests, func(a, b Guest) int {
		return slices.Index(codec.EnrolledNames, a.Name) - slices.Index(codec.EnrolledNames, b.Name)
	})
	raw, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return nil, err
	}
	raw = append(raw, '\n')
	if v, err = decode(raw, run, sum); err != nil {
		return nil, err
	}
	for _, t := range allow.Targets {
		roles, err := volumeRoles(clusterFile, t)
		if err != nil {
			return nil, err
		}
		if err := v.consistent(allow, digest(clusterFile), roles); err != nil {
			return nil, err
		}
		g := v.Guests[slices.IndexFunc(v.Guests, func(g Guest) bool { return g.Name == t.Name })] // consistent found each one
		if err := v.agree(allow, roles, g, codec.Request{}); err != nil {
			return nil, err
		}
	}
	return raw, nil
}
