package admin

import (
	"bytes"
	"errors"
	"fmt"
	"slices"
	"strconv"
)

// Administrative privilege policy (EM24; docs/spec/Administration.md,
// "Privilege levels and the recovery administrator"). Principals are kernel
// peer UIDs only. Each level admits exactly its listed UIDs: no implicit
// daemon UID, no implicit root, no GID match and no inheritance between
// levels. The admin1.0 server still admits only the daemon UID and denies
// Recovery for every UID; a Policy used as Config.Authorize can only narrow.

// Policy schema and bounds.
const (
	PolicySchema        = "homelabfs.admin-policy/1"
	MaxPolicyPrincipals = 16
	maxPolicyDocument   = 16 << 10
)

// Policy lists the allowed principals per level. Realm is the approval
// realm whose principal subject is "uid:<decimal uid>".
type Policy struct {
	Schema    string   `json:"schema"`
	DaemonUID uint32   `json:"daemon_uid"`
	Realm     string   `json:"realm"`
	Read      []uint32 `json:"read"`
	Control   []uint32 `json:"control"`
	Recovery  []uint32 `json:"recovery"`
}

// Validate enforces the schema, a nonzero realm, sorted unique bounded
// lists, Control only for the daemon UID, Recovery never for the daemon UID
// and every Recovery principal also listed for Read (status).
func (p Policy) Validate() error {
	if p.Schema != PolicySchema {
		return fmt.Errorf("admin: policy schema %q", p.Schema)
	}
	err := checkUUID(p.Realm)
	for _, l := range []struct {
		name string
		uids []uint32
	}{{"read", p.Read}, {"control", p.Control}, {"recovery", p.Recovery}} {
		err = errors.Join(err, checkUIDSet(l.name, l.uids))
	}
	for _, u := range p.Control {
		if u != p.DaemonUID {
			err = errors.Join(err, fmt.Errorf("admin: policy control uid %d is not the daemon uid", u))
		}
	}
	for _, u := range p.Recovery {
		if u == p.DaemonUID {
			err = errors.Join(err, errors.New("admin: policy grants recovery to the daemon uid"))
		}
		if !slices.Contains(p.Read, u) {
			err = errors.Join(err, fmt.Errorf("admin: policy recovery uid %d lacks status", u))
		}
	}
	return err
}

func checkUIDSet(name string, uids []uint32) error {
	if len(uids) > MaxPolicyPrincipals {
		return fmt.Errorf("admin: policy %s lists %d principals", name, len(uids))
	}
	for i := 1; i < len(uids); i++ {
		if uids[i-1] >= uids[i] {
			return fmt.Errorf("admin: policy %s is not a sorted set", name)
		}
	}
	return nil
}

// Allows reports whether the kernel-observed peer is listed for level. An
// invalid policy or an undefined level admits nobody.
func (p Policy) Allows(peer Peer, level Level) bool {
	if p.Validate() != nil {
		return false
	}
	switch level {
	case Read:
		return slices.Contains(p.Read, peer.UID)
	case Control:
		return slices.Contains(p.Control, peer.UID)
	case Recovery:
		return slices.Contains(p.Recovery, peer.UID)
	}
	return false
}

// Authorize returns the policy as a Config.Authorize restriction hook.
func (p Policy) Authorize() func(Peer, Level) bool {
	return func(peer Peer, level Level) bool { return p.Allows(peer, level) }
}

// EncodePolicy validates and returns canonical policy bytes. Nil lists
// encode as [].
func EncodePolicy(p Policy) ([]byte, error) {
	for _, l := range []*[]uint32{&p.Read, &p.Control, &p.Recovery} {
		if *l == nil {
			*l = []uint32{}
		}
	}
	if err := p.Validate(); err != nil {
		return nil, err
	}
	return canonicalDocument(p)
}

// DecodePolicy accepts only exact canonical policy bytes.
func DecodePolicy(data []byte) (Policy, error) {
	var p Policy
	if err := strictJSON(data, maxPolicyDocument, &p); err != nil {
		return Policy{}, err
	}
	b, err := EncodePolicy(p)
	if err != nil {
		return Policy{}, err
	}
	if !bytes.Equal(b, data) {
		return Policy{}, errors.New("admin: noncanonical policy")
	}
	return p, nil
}

// ApproverSubject is the approval principal subject of a kernel UID.
func ApproverSubject(uid uint32) string { return "uid:" + strconv.FormatUint(uint64(uid), 10) }
