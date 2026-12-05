package guestbridge

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"git.buetow.org/homelabfs/internal/fsservice"

	"git.buetow.org/homelabfs/internal/fsapi"
)

// result encodes a planned outcome for the guest, issuing the capabilities
// it carries into the session's grant table. 8q4: on any error every grant
// issued during the call is removed again, so a refusal leaves the table as
// it found it. The private path (prepareValidationResult) already ran on a
// staged session copy it discards on error; the live path (finalizeResult)
// works on the live session, where the ROOT/LOOKUP/CREATE/READDIR grants
// used to stay behind when a later check (capacity, CREATE's handle, the
// next issue) refused.
//
// Rolling back, rather than moving every check before the first issue, is
// the one mechanism that covers issue's own errors too (NoSpace at the
// capability limit, NameTooLong ancestry, randomness), which cannot be known
// before issuing, and it keeps covering any check added later. The
// successful path is unchanged: encodeResult issues in the same order and
// encodes the same capabilities and entries.
func (s *Service) result(ctx context.Context, b Binding, out Outcome) (json.RawMessage, error) {
	issued := &resultGrants{s: s, b: b}
	raw, err := s.encodeResult(b, out, issued)
	if err != nil {
		issued.rollback()
	}
	return raw, err
}

// resultGrants issues the grants of one result call and remembers their
// tokens so that call can roll them back when it refuses.
type resultGrants struct {
	s      *Service
	b      Binding
	tokens []string
}

func (g *resultGrants) issue(a fsapi.Attr, kind string, rights uint32, handle fsapi.OpenHandle, path []ancestor) (Capability, error) {
	cap, err := g.s.issue(g.b, a, kind, rights, handle, path)
	if err == nil {
		g.tokens = append(g.tokens, cap.Token)
	}
	return cap, err
}

// rollback deletes the remembered grants outright instead of releasing them
// to tombstones: their tokens were never returned to the guest, so no
// identity was handed out that a nonreuse tombstone must keep, and deleting
// only lowers the checkpoint footprint issue admitted.
func (g *resultGrants) rollback() {
	g.s.mu.Lock()
	defer g.s.mu.Unlock()
	ss := g.s.sessions[g.b.Context.Session]
	if ss == nil {
		return
	}
	for _, token := range g.tokens {
		delete(ss.Grants, token)
	}
	g.tokens = nil
}

// encodeResult is result's body; it issues every grant through issued. 8q4
// split it into the helpers below (publication check, OK-result encoding,
// ancestry, capabilities, capacity) without changing their order.
func (s *Service) encodeResult(b Binding, out Outcome, issued *resultGrants) (json.RawMessage, error) {
	if err := s.checkPublication(b, out); err != nil {
		return nil, err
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
		if err := s.encodeOK(b, out, r, issued); err != nil {
			return nil, err
		}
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

// checkPublication checks the outcome's publication: none under validation,
// otherwise a valid one under the binding's authority, with a result
// reference and serial for a protected mutation.
func (s *Service) checkPublication(b Binding, out Outcome) error {
	if s.config.Validation != nil {
		if string(out.Publication) != "null" {
			return fsapi.Unavailable
		}
		return nil
	}
	publication, err := Canonical(out.Publication)
	if err != nil || validatePublication(publication) != nil {
		return fsapi.Unavailable
	}
	pub := publication.(map[string]any)
	if text(pub["authority_hash"]) != b.Context.AuthorityHash {
		return fsapi.Stale
	}
	if protectedMutation(b.Call.Intent.Opcode) && (pub["result_ref"] == nil || !uintRange(pub["serial"], 1, ^uint64(0))) {
		return fsapi.Unavailable
	}
	return nil
}

// encodeOK fills r for a successful outcome: attributes, capabilities (in
// PATH/ROOT, DOMAIN, DESCRIPTION order), READDIR entries and capacity, then
// ends the lifetimes the call releases. Every grant goes through issued.
func (s *Service) encodeOK(b Binding, out Outcome, r map[string]any, issued *resultGrants) error {
	op := b.Call.Intent.Opcode
	var a arguments
	if e := json.Unmarshal(b.Call.Intent.Args, &a); e != nil {
		return e
	}
	ancestors, e := s.resultAncestors(b, a, out)
	if e != nil {
		return e
	}
	if out.Result.Attr != nil {
		if e = out.Result.Attr.Validate(); e != nil {
			return e
		}
		r["attributes"] = wireAttr(*out.Result.Attr)
	}
	caps, e := resultCapabilities(op, a, out, ancestors, issued)
	if e != nil {
		return e
	}
	r["capabilities"] = caps
	if op == "READDIR" {
		entries, e := s.readdirEntries(b, a, out, issued)
		if e != nil {
			return e
		}
		r["entries"] = entries
	}
	if out.Result.Capacity != nil {
		if r["capacity"], e = wireCapacity(*out.Result.Capacity); e != nil {
			return e
		}
	}
	s.finishLifetime(b, a)
	return nil
}

// resultAncestors returns the ancestry a new PATH or DESCRIPTION grant
// inherits: the parent's plus the new entry for LOOKUP/CREATE/MKDIR/SYMLINK
// (IO when the parent grant or the attributes are missing), the object's
// for OPEN/GETATTR/TRUNCATE/SETATTR.
func (s *Service) resultAncestors(b Binding, a arguments, out Outcome) ([]ancestor, error) {
	op := b.Call.Intent.Opcode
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
	return ancestors, nil
}

// resultCapabilities issues the call's capabilities in wire order: PATH (or
// ROOT then DOMAIN) for ROOT/LOOKUP/CREATE/MKDIR/SYMLINK, then DESCRIPTION
// for OPEN/CREATE. CREATE's handle check runs after its PATH grant, which
// result rolls back on refusal (8q4).
func resultCapabilities(op string, a arguments, out Outcome, ancestors []ancestor, issued *resultGrants) ([]any, error) {
	caps := []any{}
	if oneOf(op, "ROOT", "LOOKUP", "CREATE", "MKDIR", "SYMLINK") {
		path, err := pathCapabilities(op, out, ancestors, issued)
		if err != nil {
			return nil, err
		}
		caps = append(caps, path...)
	}
	if op == "OPEN" || op == "CREATE" {
		cap, err := descriptionCapability(a, out, ancestors, issued)
		if err != nil {
			return nil, err
		}
		caps = append(caps, cap)
	}
	return caps, nil
}

// pathCapabilities issues the PATH grant, or for ROOT the ROOT and DOMAIN
// grants.
func pathCapabilities(op string, out Outcome, ancestors []ancestor, issued *resultGrants) ([]any, error) {
	if out.Result.Attr == nil {
		return nil, fsapi.IO
	}
	kind := "PATH"
	if op == "ROOT" {
		kind = "ROOT"
	}
	cap, e := issued.issue(*out.Result.Attr, kind, 63, 0, ancestors)
	if e != nil {
		return nil, e
	}
	caps := []any{cap}
	if op == "ROOT" {
		domain, e := issued.issue(*out.Result.Attr, "DOMAIN", 0, 0, nil)
		if e != nil {
			return nil, e
		}
		caps = append(caps, domain)
	}
	return caps, nil
}

// descriptionCapability issues the DESCRIPTION grant of an opened handle,
// with read and write rights from the open flags' access mode.
func descriptionCapability(a arguments, out Outcome, ancestors []ancestor, issued *resultGrants) (Capability, error) {
	if out.Result.Attr == nil || out.Result.Handle == 0 {
		return Capability{}, fsapi.IO
	}
	rights := uint32(32)
	flags := a.flags()
	if flags.Access != fsapi.WriteOnly {
		rights |= 1
	}
	if flags.Access != fsapi.ReadOnly {
		rights |= 2
	}
	return issued.issue(*out.Result.Attr, "DESCRIPTION", rights, out.Result.Handle, ancestors)
}

// wireCapacity encodes a capacity, refusing (IO) free counts above their
// totals. It runs after the call's grants were issued; result rolls them
// back on refusal (8q4).
func wireCapacity(c fsapi.Capacity) (any, error) {
	if c.ObjectsFree > c.Objects || c.BytesFree > c.Bytes {
		return nil, fsapi.IO
	}
	return map[string]any{"objects": c.Objects, "objects_free": c.ObjectsFree, "bytes": c.Bytes, "bytes_free": c.BytesFree}, nil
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
// Stale is returned when the listed directory's grant is gone. Entry grants
// go through issued, so an issue error at entry i lets result roll back the
// grants of entries 0..i-1 (8q4).
func (s *Service) readdirEntries(b Binding, a arguments, out Outcome, issued *resultGrants) ([]any, error) {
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
		// marshalling) are not among the checks 7q4 made definite. result
		// rolls back the entry grants already issued (8q4).
		g, e := issued.issue(attr, "PATH", 63, 0, path)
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
		process := a.text("process")
		ss.Exited[process] = a.number("exit_sequence")
		dropExitedCloses(ss.CloseSequences, process)
	}
}

// dropExitedCloses removes the close sequences of process, whose PROCESS_EXIT
// just completed (task jt4). Every later DESCRIPTION_CLOSE of that process is
// refused STALE by its Exited marker, which is kept for the session (its
// credential rows go later, at retirement: PruneExitedCredentials, rt4)
// (admitCredentials; protocol spec: after PROCESS_EXIT, DESCRIPTION_CLOSE
// "remains refused"), before its close sequence is read. So the entries
// guard nothing any more, and dropping them here keeps CloseSequences bounded
// by the (description, process) pairs of processes that have not exited.
// It runs where Exited is set, so the protected snapshot and the bridge row
// always agree, and a replay of the exit drops nothing more.
func dropExitedCloses(closes map[string]uint64, process string) {
	for key := range closes {
		if _, closer, _ := strings.Cut(key, ":"); closer == process {
			delete(closes, key)
		}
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
