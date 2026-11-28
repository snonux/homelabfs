package guestbridge

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/snonux/homelabfs/internal/fsservice"

	"github.com/snonux/homelabfs/internal/fsapi"
)

func (s *Service) result(ctx context.Context, b Binding, out Outcome) (json.RawMessage, error) {
	var e error
	if s.config.Validation != nil {
		if string(out.Publication) != "null" {
			return nil, fsapi.Unavailable
		}
	} else {
		publication, err := Canonical(out.Publication)
		if err != nil || validatePublication(publication) != nil {
			return nil, fsapi.Unavailable
		}
		pub := publication.(map[string]any)
		if text(pub["authority_hash"]) != b.Context.AuthorityHash {
			return nil, fsapi.Stale
		}
		if protectedMutation(b.Call.Intent.Opcode) && (pub["result_ref"] == nil || !uintRange(pub["serial"], 1, ^uint64(0))) {
			return nil, fsapi.Unavailable
		}
	}
	if !out.Result.Code.Valid() || out.Result.Count < 0 || len(out.Result.Data) > 65536 {
		return nil, fsapi.IO
	}
	resultCode := errnoNames()[out.Result.Code]
	if out.DelegatedError != nil {
		if !errors.Is(out.DelegatedError, fsservice.ErrDelegatedFileTooLarge) || b.Call.Intent.Opcode != "WRITE" || out.Result.Code != fsapi.OK || out.Result.Count != 0 || len(out.Result.Data) != 0 || out.Result.Attr != nil || len(out.EntryAttributes) != 0 {
			return nil, fsapi.IO
		}
		resultCode = "FileTooLarge"
	}
	r := map[string]any{"code": resultCode, "count": uint64(out.Result.Count), "data": hex.EncodeToString(out.Result.Data), "attributes": nil, "capabilities": []any{}, "entries": []any{}, "capacity": nil, "publication": json.RawMessage(out.Publication)}
	if out.Result.Code == fsapi.OK && out.DelegatedError == nil {
		op := b.Call.Intent.Opcode
		var a arguments
		if e = json.Unmarshal(b.Call.Intent.Args, &a); e != nil {
			return nil, e
		}
		var ancestors []ancestor
		if oneOf(op, "LOOKUP", "CREATE", "MKDIR", "SYMLINK") {
			parent := a.cap("parent")
			s.mu.Lock()
			g := s.sessions[b.Context.Session].Grants[parent.Token]
			if g != nil {
				ancestors = append(ancestors, g.Ancestors...)
			}
			s.mu.Unlock()
			if g == nil || out.Result.Attr == nil {
				return nil, fsapi.IO
			}
			ancestors = append(ancestors, ancestor{Parent: capObject(parent), Object: out.Result.Attr.Object, ObjectRevision: out.Result.Attr.Revision, EntryRevision: out.EntryRevision, Name: a.raw("name")})
		}
		if oneOf(op, "OPEN", "GETATTR", "TRUNCATE", "SETATTR") {
			cap := a.cap("object")
			s.mu.Lock()
			g := s.sessions[b.Context.Session].Grants[cap.Token]
			if g != nil {
				ancestors = append(ancestors, g.Ancestors...)
			}
			s.mu.Unlock()
		}
		caps := []any{}
		if out.Result.Attr != nil {
			if e = out.Result.Attr.Validate(); e != nil {
				return nil, e
			}
			r["attributes"] = wireAttr(*out.Result.Attr)
		}
		if oneOf(op, "ROOT", "LOOKUP", "CREATE", "MKDIR", "SYMLINK") {
			if out.Result.Attr == nil {
				return nil, fsapi.IO
			}
			kind := "PATH"
			if op == "ROOT" {
				kind = "ROOT"
			}
			cap, e := s.issue(b, *out.Result.Attr, kind, 63, 0, ancestors)
			if e != nil {
				return nil, e
			}
			caps = append(caps, cap)
			if op == "ROOT" {
				domain, e := s.issue(b, *out.Result.Attr, "DOMAIN", 0, 0, nil)
				if e != nil {
					return nil, e
				}
				caps = append(caps, domain)
			}
		}
		if op == "OPEN" || op == "CREATE" {
			if out.Result.Attr == nil || out.Result.Handle == 0 {
				return nil, fsapi.IO
			}
			rights := uint32(32)
			flags := a.flags()
			if flags.Access != fsapi.WriteOnly {
				rights |= 1
			}
			if flags.Access != fsapi.ReadOnly {
				rights |= 2
			}
			cap, e := s.issue(b, *out.Result.Attr, "DESCRIPTION", rights, out.Result.Handle, ancestors)
			if e != nil {
				return nil, e
			}
			caps = append(caps, cap)
		}
		r["capabilities"] = caps
		if op == "READDIR" {
			entries, e := s.readdirEntries(b, a, out)
			if e != nil {
				return nil, e
			}
			r["entries"] = entries
		}
		if out.Result.Capacity != nil {
			c := out.Result.Capacity
			if c.ObjectsFree > c.Objects || c.BytesFree > c.Bytes {
				return nil, fsapi.IO
			}
			r["capacity"] = map[string]any{"objects": c.Objects, "objects_free": c.ObjectsFree, "bytes": c.Bytes, "bytes_free": c.BytesFree}
		}
		s.finishLifetime(b, a)
	} else {
		r["count"] = uint64(0)
		r["data"] = ""
	}
	raw, e := marshal(r)
	if e != nil {
		return nil, e
	}
	r["id"] = digest(raw)
	return marshal(r)
}

// ResultRefusal is a DEFINITE refusal of a planned outcome the bridge cannot
// encode for the guest (task 1q4). result returns it, so the private
// validation protect callback (prepareValidationResult) does too, only when
// the refusal is a pure function of the planned outcome and binding: the
// same plan at the same cut is refused again on every replay, and nothing
// (no grant, no snapshot, no effect) was taken for it, because protect runs
// on a staged copy of the session before the plan is protected.
//
// The private provider (controlledvalidation projectPlan) then protects a
// failed plan carrying Code in place of the refused one, exactly like its
// NoSpace projection, so the claim ends TERMINAL and QUERY answers the guest
// with that error. Any other protect error stays uncertain: the claim stays
// PREPARING with no plan and QUERY answers INDETERMINATE.
type ResultRefusal struct {
	Code   fsapi.Errno
	Reason string
}

func (r *ResultRefusal) Error() string {
	return "definite result refusal " + r.Code.Error() + ": " + r.Reason
}

// Unwrap keeps errors.Is(err, fsapi.IO) checks working.
func (r *ResultRefusal) Unwrap() error { return r.Code }

// DefiniteResultRefusal reports the code of a definite ResultRefusal in err's
// chain. fsapi.OK is never a refusal and is ignored.
func DefiniteResultRefusal(err error) (fsapi.Errno, bool) {
	var refusal *ResultRefusal
	if !errors.As(err, &refusal) || refusal.Code == fsapi.OK {
		return 0, false
	}
	return refusal.Code, true
}

// readdirEntries encodes a READDIR page's entries, issuing one transient PATH
// grant per entry under the listed directory's ancestry. checkReaddirPage
// first refuses (IO, definite) a page the guest's hfs_iterate would reject;
// Stale is returned when the listed directory's grant is gone.
func (s *Service) readdirEntries(b Binding, a arguments, out Outcome) ([]any, error) {
	cap := a.cap("object")
	if err := checkReaddirPage(out, capObject(cap)); err != nil {
		return nil, err
	}
	// Stale stays a plain, uncertain error: it reads the session's grant
	// table, which is mutable state rather than the planned outcome.
	s.mu.Lock()
	parent := s.sessions[b.Context.Session].Grants[cap.Token]
	var prefix []ancestor
	if parent != nil {
		prefix = append(prefix, parent.Ancestors...)
	}
	s.mu.Unlock()
	if parent == nil {
		return nil, fsapi.Stale
	}
	entries := []any{}
	for i, entry := range out.Result.Entries {
		attr := out.EntryAttributes[i]
		path := append(append([]ancestor(nil), prefix...), ancestor{Parent: capObject(cap), Object: entry.Object, ObjectRevision: attr.Revision, EntryRevision: entry.Revision, Name: entry.Name})
		// An issue error stays as it is: NoSpace has its own failed-plan
		// projection, and the others (name/ancestry bounds, randomness,
		// marshalling) are not among the checks 7q4 made definite.
		g, e := s.issue(b, attr, "PATH", 63, 0, path)
		if e != nil {
			return nil, e
		}
		entries = append(entries, map[string]any{"name": hex.EncodeToString([]byte(entry.Name)), "capability": g, "attributes": wireAttr(attr)})
	}
	return entries, nil
}

// checkReaddirPage refuses, as a definite IO ResultRefusal, a READDIR page
// the guest's hfs_iterate must reject as malformed and block the session on:
//   - an entry-attribute count that differs from the entry count;
//   - top-level attributes missing or not the listed directory's (zp4,
//     R26-1: the guest decodes them before any entry; definite since 1q4);
//   - entry names not strictly ascending (this also rejects an empty first
//     name) or equal to the control name;
//   - an entry naming another object than its attributes, or attributes
//     failing fsapi.Attr.Validate.
//
// 7q4: every check reads only the planned outcome and the listed object
// named by the binding, so the same plan is refused again on every replay.
// It checks the whole page before readdirEntries reads the parent grant or
// issues any entry grant, so nothing is taken when it refuses, neither on
// the staged session copy prepareValidationResult protects from nor on a
// live session. (Before 7q4 the entry checks ran inside the issuing loop: a
// refusal at entry i followed grants for entries 0..i-1 on the staged copy,
// which prepareValidationResult discarded because result returned an error.)
// The private provider then protects a TERMINAL failed IO plan and QUERY
// answers the guest IO, instead of leaving the claim PREPARING until the
// guest's 30 s deadline.
func checkReaddirPage(out Outcome, dir fsapi.ObjectID) error {
	refuse := func(reason string) error { return &ResultRefusal{Code: fsapi.IO, Reason: reason} }
	if len(out.EntryAttributes) != len(out.Result.Entries) {
		return refuse(fmt.Sprintf("READDIR page with %d entry attributes for %d entries", len(out.EntryAttributes), len(out.Result.Entries)))
	}
	if out.Result.Attr == nil || out.Result.Attr.Kind != fsapi.Directory || out.Result.Attr.Object != dir {
		return refuse("READDIR page without the listed directory's attributes")
	}
	last := ""
	for i, entry := range out.Result.Entries {
		attr := out.EntryAttributes[i]
		switch {
		case entry.Name <= last:
			return refuse(fmt.Sprintf("READDIR entry %d name not after the previous entry's", i))
		case entry.Name == ControlName:
			return refuse(fmt.Sprintf("READDIR entry %d uses the control name", i))
		case entry.Object != attr.Object:
			return refuse(fmt.Sprintf("READDIR entry %d object differs from its attributes' object", i))
		case attr.Validate() != nil:
			return refuse(fmt.Sprintf("READDIR entry %d attributes invalid", i))
		}
		last = entry.Name
	}
	return nil
}
func (s *Service) issue(b Binding, a fsapi.Attr, kind string, rights uint32, handle fsapi.OpenHandle, path []ancestor) (Capability, error) {
	if len(path) > 256 {
		return Capability{}, fsapi.NoSpace
	}
	total := 0
	wire := []any{}
	for _, p := range path {
		total += len(p.Name)
		wire = append(wire, []any{[]string{p.Object.Home.String(), p.Object.Allocation.String()}, p.ObjectRevision, p.EntryRevision, hex.EncodeToString([]byte(p.Name))})
	}
	if total > 16384 {
		return Capability{}, fsapi.NameTooLong
	}
	raw, e := marshal(wire)
	if e != nil {
		return Capability{}, e
	}
	cred, e := marshal(b.Call.Credentials)
	if e != nil {
		return Capability{}, e
	}
	token, e := randomToken()
	if e != nil {
		return Capability{}, e
	}
	cap := Capability{Token: token, Kind: kind, Scope: b.Context, Home: a.Object.Home.String(), Allocation: a.Object.Allocation.String(), Rights: rights, Revision: a.Revision, CredentialHash: digest(cred), AncestorsHash: digest(raw)}
	if kind == "DESCRIPTION" {
		id, e := randomUUID()
		if e != nil {
			return Capability{}, e
		}
		cap.Description = &id
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	ss := s.sessions[b.Context.Session]
	if liveGrants(ss.Grants) >= s.config.MaxCapabilities || len(ss.Grants) >= s.config.MaxCapabilityIdentities {
		return Capability{}, fsapi.NoSpace
	}
	if _, exists := ss.Grants[token]; exists {
		return Capability{}, fsapi.NoSpace
	}
	issued := &grant{Cap: cap, Ancestors: append([]ancestor(nil), path...), Handle: handle, NoLookup: b.Call.Intent.Opcode == "READDIR" || kind == "ROOT" || kind == "DOMAIN"}
	if b.Call.Intent.Opcode == "READDIR" {
		// READDIR_CLEANUP must not grow the snapshot, so a transient grant
		// names its releasing READDIR when it is issued.
		issued.Owner = claimNumber(b.Call.Claim)
	}
	ss.Grants[token] = issued
	if err := s.checkpointAdmissionLocked(false); err != nil {
		delete(ss.Grants, token)
		return Capability{}, err
	}
	return cap, nil
}
func (s *Service) finishLifetime(b Binding, a arguments) {
	s.mu.Lock()
	defer s.mu.Unlock()
	ss := s.sessions[b.Context.Session]
	switch b.Call.Intent.Opcode {
	case "FORGET":
		if g := ss.Grants[a.cap("object").Token]; g != nil {
			g.Released = true
			g.Owner = claimNumber(b.Call.Claim)
		}
	case "DESCRIPTION_RELEASE":
		if g := ss.Grants[a.cap("description").Token]; g != nil {
			if s.privateValidation() {
				g.Sequence = a.number("release_sequence")
			}
			g.Released = true
			g.Owner = claimNumber(b.Call.Claim)
		}
	case "DESCRIPTION_CLOSE":
		if s.privateValidation() {
			ss.CloseSequences[a.cap("description").Token+":"+a.text("process")] = a.number("close_sequence")
		}
	case "PROCESS_EXIT":
		ss.Exited[a.text("process")] = a.number("exit_sequence")
	}
}
func capNeeds(in Intent) int {
	switch in.Opcode {
	case "ROOT", "CREATE":
		return 2
	case "LOOKUP", "MKDIR", "SYMLINK", "OPEN":
		return 1
	case "READDIR":
		var a arguments
		_ = json.Unmarshal(in.Args, &a)
		return int(a.number("limit"))
	}
	return 0
}
func wireAttr(a fsapi.Attr) any {
	return map[string]any{"object_home": a.Object.Home.String(), "object_allocation": a.Object.Allocation.String(), "kind": map[fsapi.Kind]string{fsapi.Regular: "REGULAR", fsapi.Directory: "DIRECTORY", fsapi.Symlink: "SYMLINK"}[a.Kind], "uid": a.UID, "gid": a.GID, "mode": a.Mode, "size": a.Size, "nlink": a.Nlink, "revision": a.Revision, "atime": wireTime(a.Atime), "mtime": wireTime(a.Mtime), "ctime": wireTime(a.Ctime)}
}
func wireTime(t fsapi.Timestamp) any {
	return map[string]any{"seconds": t.Seconds, "nanos": t.Nanoseconds}
}
func errnoNames() map[fsapi.Errno]string {
	return map[fsapi.Errno]string{fsapi.OK: "OK", fsapi.Invalid: "Invalid", fsapi.NotFound: "NotFound", fsapi.Exists: "Exists", fsapi.Permission: "Permission", fsapi.ReadOnlyFS: "ReadOnlyFS", fsapi.NotDirectory: "NotDirectory", fsapi.IsDirectory: "IsDirectory", fsapi.NotEmpty: "NotEmpty", fsapi.CrossDevice: "CrossDevice", fsapi.Unsupported: "Unsupported", fsapi.NoSpace: "NoSpace", fsapi.Quota: "Quota", fsapi.IO: "IO", fsapi.Unavailable: "Unavailable", fsapi.Stale: "Stale", fsapi.Interrupted: "Interrupted", fsapi.Busy: "Busy", fsapi.WouldBlock: "WouldBlock", fsapi.TooManyLinks: "TooManyLinks", fsapi.NameTooLong: "NameTooLong"}
}

func protectedMutation(op string) bool {
	return oneOf(op, "CREATE", "MKDIR", "SYMLINK", "WRITE", "DRAIN_WRITE", "TRUNCATE", "SETATTR", "RENAME", "LINK", "UNLINK", "RMDIR", "SYNC")
}

// liveGrants excludes retired authority without removing nonreused identities.
func liveGrants(grants map[string]*grant) int {
	n := 0
	for _, g := range grants {
		if g != nil && !g.Released {
			n++
		}
	}
	return n
}
