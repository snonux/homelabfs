//go:build linux

package nodemount

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
)

// fixedOptions are the mount options of docs/spec/CSI.md "Mount options"
// without the ports. The last two are the profile NFS6 measured
// (docs/NFS6-result.md): another client's change shows after about 1 s.
var fixedOptions = []string{"vers=3", "proto=tcp", "mountproto=tcp", "nolock", "hard", "timeo=600", "retrans=2",
	"actimeo=1", "lookupcache=positive"}

// shown is how the kernel lists a requested option in mountinfo.
func shown(o string) []string {
	if v, ok := strings.CutPrefix(o, "actimeo="); ok {
		return []string{"acregmin=" + v, "acregmax=" + v, "acdirmin=" + v, "acdirmax=" + v}
	}
	if o == "lookupcache=positive" {
		return []string{"lookupcache=pos"}
	}
	return []string{o}
}

// unwanted are options that change what the mount promises. The kernel shows
// each of them only if it is set. checkOptions refuses every one that is not
// exactly what was asked for, so a second, different value is refused too.
var unwanted = []string{"soft", "softerr", "softreval", "noac", "nocto", "lookupcache", "acregmin", "acregmax",
	"acdirmin", "acdirmax", "noresvport", "fsc", "nosharecache"}

// noPrivilege are the options of every mount, the binds included: the volume is
// mounted in the guest's root namespace, where a pod's setuid file or device node
// must mean nothing. The kernel keeps them for each mount, as it does ro.
var noPrivilege = []string{"nosuid", "nodev"}

func mode(r Record) string {
	if r.ReadOnly {
		return "ro"
	}
	return "rw"
}

// options are those that the superblock has.
func (m *Manager) options(r Record) []string {
	return append([]string{fmt.Sprintf("port=%d", r.Port), fmt.Sprintf("mountport=%d", r.Port)}, m.opts...)
}

func (m *Manager) mountArgv(r Record) []string {
	if !r.bind() {
		all := slices.Concat([]string{mode(r)}, noPrivilege, m.options(r))
		return []string{m.c.Mount, "-t", "nfs", "-o", strings.Join(all, ","), r.Source, r.Target}
	}
	// A bind copies the staged mount's options; with any option of its own, mount
	// sets them all again. So each is named.
	bind := []string{"bind"}
	if r.ReadOnly {
		bind = append(bind, "ro")
	}
	return []string{m.c.Mount, "-o", strings.Join(append(bind, noPrivilege...), ","), r.Staged, r.Target}
}

// StageRequest asks for the NFS mount of one view.
type StageRequest struct {
	ID       Identity // Publication must be 0
	Target   string
	Port     uint16 // of the view's export
	ReadOnly bool
	// FileID is the inode number of the view's root, from the host.
	FileID uint64
}

// PublishRequest asks for a bind mount of a staged mount.
type PublishRequest struct {
	ID       Identity // Publication must not be 0
	Staged   string   // the staged mount's target
	Target   string
	ReadOnly bool
}

// Stage makes the NFS mount, or joins or confirms the identical earlier
// request, and returns only after the identity check. The caller holds the
// host's stage generation; the directory's parent must exist.
func (m *Manager) Stage(ctx context.Context, q StageRequest) (Record, error) {
	want := Record{Format: recordFormat, ID: q.ID, Target: q.Target, Source: sourceOf(m.c.Server), Port: q.Port, ReadOnly: q.ReadOnly, FileID: q.FileID}
	if err := errors.Join(checkIdentity(q.ID), checkPath(q.Target)); err != nil || q.ID.Publication != 0 || q.Port == 0 || q.FileID == 0 {
		return Record{}, fail(CodeInvalid, "request", "stage %+v: %w", q, err)
	}
	return m.attach(ctx, want)
}

// Publish checks the staged mount, bind-mounts it at the target and checks the
// target the same way.
func (m *Manager) Publish(ctx context.Context, q PublishRequest) (Record, error) {
	if err := errors.Join(checkIdentity(q.ID), checkPath(q.Target), checkPath(q.Staged)); err != nil || q.ID.Publication == 0 || q.Target == q.Staged {
		return Record{}, fail(CodeInvalid, "request", "publish %+v: %w", q, err)
	}
	s, err := m.acquire(ctx, q.Staged)
	if err != nil {
		return Record{}, err
	}
	staged := m.get(s)
	if err = stagedFor(staged, q.ID); err == nil {
		err = m.verify(ctx, s, staged)
	}
	s.release()
	if err != nil {
		return Record{}, err
	}
	if staged.ReadOnly && !q.ReadOnly {
		return Record{}, fail(CodeInvalid, "request", "a writable publication of a read-only stage")
	}
	return m.attach(ctx, Record{Format: recordFormat, ID: q.ID, Target: q.Target, Staged: q.Staged, Source: staged.Source,
		Port: staged.Port, ReadOnly: q.ReadOnly, FileID: staged.FileID})
}

func stagedFor(staged Record, id Identity) error {
	id.Publication = 0
	if staged.Phase != PhaseMounted || staged.ID != id {
		return fail(CodeUnavailable, "not-staged", "no verified staged mount of %+v", id)
	}
	return nil
}

func (m *Manager) attach(ctx context.Context, want Record) (Record, error) {
	e, err := m.acquire(ctx, want.Target)
	if err != nil {
		return Record{}, err
	}
	defer e.release()
	r := m.get(e)
	if err := admit(r, want); err != nil {
		return r, err
	}
	if r.Phase == PhaseMounting {
		return m.settle(ctx, e, false)
	}
	if r.Phase == PhaseUnmounting { // a refused mount that is still there
		return m.reject(ctx, e, r.Mismatch)
	}
	if r.Phase == PhaseMounted {
		return r, m.verify(ctx, e, r)
	}
	if err := m.launch(ctx, e, want); err != nil {
		return m.get(e), err
	}
	return m.settle(ctx, e, true)
}

// admit decides whether the target's record r lets want go on.
func admit(r, want Record) error {
	switch {
	case r.Phase == "":
		return nil
	case r.bind() != want.bind():
		return fail(CodeRefused, "target-conflict", "%s has a record of another kind", r.Target)
	case want.ID.older(r.ID) || r.Phase.retired() && !r.ID.older(want.ID):
		return fail(CodeRefused, "stale-generation", "%+v is retired or older than %+v", want.ID, r.ID)
	case r.Phase.retired():
		return nil
	case r.ID != want.ID:
		return fail(CodeUnavailable, "older-mount", "%s still belongs to %+v: unmount it first", r.Target, r.ID)
	case r.Retiring || r.Phase == PhaseUnmounting && r.Mismatch == "":
		return fail(CodeUnavailable, "unmounting", "%+v is being unmounted", r.ID)
	case r.Phase != PhaseFailed && !r.same(want): // nothing is mounted after a failure
		return fail(CodeRefused, "target-conflict", "%+v was recorded with other parameters", r.ID)
	}
	return nil
}

// launch starts the mount child after proving that the target is free and that
// no older mount of the view exists.
func (m *Manager) launch(ctx context.Context, e *entry, want Record) error {
	state, err := m.export(ctx, want.ID)
	if err != nil {
		return err
	}
	if state.Answer != AnswerServing {
		return fail(CodeUnavailable, "not-serving", "the export answers %q", state.Answer)
	}
	here, err := m.one(want.Target)
	if err != nil {
		return err
	}
	if here != nil {
		return fail(CodeRefused, "unknown-mount", "%s on %s is in no record; it is preserved", here.Source, here.Target)
	}
	if !want.bind() {
		if err := m.absent(want, "older-mount"); err != nil {
			return err
		}
	}
	if err := m.sys.prepare(want.Target); err != nil {
		return &Error{Code: CodeRefused, Reason: "target-directory", Err: err}
	}
	bootID, err := m.sys.bootID()
	if err != nil {
		return &Error{Code: CodeInternal, Reason: "boot-id", Err: err}
	}
	_, err = m.start(e, "mount", m.mountArgv(want), func(r *Record) error {
		if err := m.conflicts(want); err != nil {
			return err
		}
		next := want
		next.Child = r.Child
		if r.ID == want.ID {
			next.Mounts, next.Waits = r.Mounts, r.Waits
		}
		*r = next
		r.BootID, r.Phase, r.MountAuthority = bootID, PhaseMounting, state.Authority
		r.Mounts++
		return nil
	})
	if r := m.get(e); err != nil && r.Phase == PhaseMounting && r.Child == "" {
		_, uerr := m.update(e, func(r *Record) error { r.Phase = PhaseFailed; return nil })
		return errors.Join(err, uerr)
	}
	return err
}

// conflicts checks want against the other records; the caller holds m.mu. The
// view is compared as well as the export: the host may give it another port.
func (m *Manager) conflicts(want Record) error {
	if want.bind() {
		s := m.entries[want.Staged]
		if s == nil {
			return fail(CodeUnavailable, "not-staged", "%s", want.Staged)
		}
		return stagedFor(s.rec, want.ID)
	}
	for target, o := range m.entries {
		if target != want.Target && o.rec.Holds() && !o.rec.bind() &&
			(o.rec.Source == want.Source && o.rec.Port == want.Port || o.rec.ID.Volume == want.ID.Volume && o.rec.ID.View == want.ID.View) {
			return fail(CodeUnavailable, "older-mount", "%s holds the same export or view", target)
		}
	}
	return nil
}

// absent proves that no mount namespace of the guest lists r's export and that
// no superblock of it is left.
func (m *Manager) absent(r Record, reason string) error {
	all, err := m.sys.allMounts()
	if err != nil {
		return &Error{Code: CodeInternal, Reason: "mount-namespaces", Err: err}
	}
	for _, x := range all {
		if x.ofExport(r.Source, r.Port) {
			return fail(CodeUnavailable, reason, "%s port %d is mounted at %s in some mount namespace", r.Source, r.Port, x.Target)
		}
	}
	return m.written(r)
}

// Clear proves, before the host is asked for a stage and so before the view's
// port is known, that the guest has no mount and no superblock that could be the
// view's: every one of the server must belong to the port of another view's
// record. It changes no mount. Until it succeeds the host must not be asked to
// serve the view, because an older mount could then write under the new stage.
func (m *Manager) Clear(volume, view string) error {
	explained := map[uint16]bool{}
	read := func() error {
		m.mu.Lock()
		defer m.mu.Unlock()
		for target, e := range m.entries {
			if err := e.settle(); err != nil {
				return err
			}
			switch r := e.rec; {
			case !r.Holds():
			case r.ID.Volume == volume && r.ID.View == view:
				return fail(CodeUnavailable, "older-mount", "%s still belongs to %+v", target, r.ID)
			default:
				explained[r.Port] = true
			}
		}
		return nil
	}
	if err := read(); err != nil {
		return err
	}
	mounts, err := m.sys.allMounts()
	if err != nil {
		return &Error{Code: CodeInternal, Reason: "mount-namespaces", Err: err}
	}
	alive, err := m.sys.superblocks()
	if err != nil {
		return &Error{Code: CodeInternal, Reason: "superblocks", Err: err}
	}
	// Again: another view can have been mounted during the scan.
	if err := read(); err != nil {
		return err
	}
	source := sourceOf(m.c.Server)
	for _, x := range mounts {
		p, _ := option(x.SBOptions, "port")
		port, err := strconv.ParseUint(p, 10, 16)
		if x.Source == source && (err != nil || !explained[uint16(port)]) {
			return fail(CodeUnavailable, "older-mount", "%s port %q is mounted at %s in some mount namespace and in no record", source, p, x.Target)
		}
	}
	for _, s := range alive {
		if s.server == m.c.Server && !explained[s.port] {
			return fail(CodeUnavailable, "superblock-alive", "the kernel still holds data of %s port %d, which is in no record", source, s.port)
		}
	}
	return nil
}

// written proves that the kernel has no superblock of r's export left, and so
// no dirty page that it could still write.
func (m *Manager) written(r Record) error {
	all, err := m.sys.superblocks()
	if err != nil {
		return &Error{Code: CodeInternal, Reason: "superblocks", Err: err}
	}
	for _, s := range all {
		if sourceOf(s.server) == r.Source && s.port == r.Port {
			return fail(CodeUnavailable, "superblock-alive", "%s port %d is unmounted, but the kernel still holds data of it", r.Source, r.Port)
		}
	}
	return nil
}

// settle joins the mount child and checks what it made. fresh says that this
// call started the child.
func (m *Manager) settle(ctx context.Context, e *entry, fresh bool) (Record, error) {
	c, r, err := m.join(ctx, e)
	if err != nil {
		return r, err
	}
	here, err := m.one(r.Target)
	if err != nil {
		return r, err
	}
	if here == nil {
		if r.Observed != nil {
			return r, fail(CodeRefused, "mount-gone", "%s is no longer mounted", r.Target)
		}
		r, err := m.update(e, func(r *Record) error { r.Phase = PhaseFailed; return nil })
		if err != nil {
			return r, err
		}
		if c == nil && !fresh {
			return r, fail(CodeUnavailable, "mount-interrupted", "an earlier mount of %s left nothing", r.Target)
		}
		return r, fail(CodeInternal, "mount-failed", "%s", c)
	}
	if err := m.ours(r, *here); err != nil {
		return r, err
	}
	if r.Observed == nil {
		if r, err = m.update(e, func(r *Record) error { r.Observed = observe(*here); return nil }); err != nil {
			return r, err
		}
	}
	err = m.verify(ctx, e, r)
	var bad *mismatch
	if errors.As(err, &bad) {
		return m.reject(ctx, e, bad.why)
	}
	if err != nil {
		return r, err
	}
	return m.update(e, func(r *Record) error { r.Phase = PhaseMounted; return nil })
}

// ours reports whether the mount at r's target is the one r's child made. The
// target was free when the child started and its command names what it mounts,
// so until the mount was observed that decides: r.Source, or for a bind also the
// local directory below the staged mount, which the child binds if the staged
// mount vanished after the check. The identity check refuses that one.
func (m *Manager) ours(r Record, here mountEntry) error {
	unknown := fail(CodeRefused, "unknown-mount", "%s on %s is not the recorded mount; it is preserved", here.Source, here.Target)
	if r.Observed != nil {
		if *observe(here) == *r.Observed {
			return nil
		}
		return unknown
	}
	if here.Source == r.Source {
		return nil
	}
	if r.bind() {
		all, err := m.sys.mounts()
		if err != nil {
			return &Error{Code: CodeInternal, Reason: "mountinfo", Err: err}
		}
		if isDirectoryBelow(all, r.Staged, here) {
			return nil
		}
	}
	return unknown
}

// reject unmounts a mount that failed the identity check, by the umount rule.
func (m *Manager) reject(ctx context.Context, e *entry, why string) (Record, error) {
	refusal := fail(CodeRefused, "identity-mismatch", "%s", why)
	r, err := m.update(e, func(r *Record) error { r.Phase, r.Mismatch = PhaseUnmounting, why; return nil })
	if err == nil {
		r, err = m.detach(ctx, e, PhaseFailed)
	}
	if err != nil {
		return r, errors.Join(refusal, err)
	}
	return r, refusal
}

// mismatch is a failed identity check.
type mismatch struct{ why string }

func (e *mismatch) Error() string { return e.why }

func differs(format string, args ...any) error {
	return &Error{Code: CodeRefused, Reason: "identity-mismatch", Err: &mismatch{fmt.Sprintf(format, args...)}}
}

// verify is the identity check of docs/spec/CSI.md step 5. A mounted record
// whose mount is gone (K04) fails it too.
func (m *Manager) verify(ctx context.Context, e *entry, r Record) error {
	here, err := m.one(r.Target)
	if err != nil {
		return err
	}
	if here == nil {
		return fail(CodeRefused, "mount-gone", "%s is no longer mounted", r.Target)
	}
	if err := m.ours(r, *here); err != nil {
		return err
	}
	if here.FSType != "nfs" || here.Root != "/" {
		return differs("type %s, root %s", here.FSType, here.Root)
	}
	if err := m.checkOptions(r, *here); err != nil {
		return err
	}
	// The parent is on a local filesystem, the target may block.
	parent, _, err := m.sys.stat(filepath.Dir(r.Target))
	if err != nil {
		return &Error{Code: CodeInternal, Reason: "stat", Err: err}
	}
	device, inode, err := m.statTarget(ctx, e, r.Target)
	if err != nil {
		return err
	}
	switch {
	case device == parent:
		return differs("%s is on its parent's device %s", r.Target, device)
	case device != here.Device:
		return differs("device %s, mountinfo says %s", device, here.Device)
	case inode != r.FileID:
		return differs("root inode %d, the host says %d", inode, r.FileID)
	}
	return nil
}

func (m *Manager) checkOptions(r Record, here mountEntry) error {
	for _, o := range append([]string{mode(r)}, noPrivilege...) {
		if !slices.Contains(here.Options, o) {
			return differs("mounted without %s: %v", o, here.Options)
		}
	}
	// A read-only bind of a writable stage has a writable superblock.
	if !r.bind() && !slices.Contains(here.SBOptions, mode(r)) {
		return differs("superblock without %s: %v", mode(r), here.SBOptions)
	}
	var expected []string
	for _, o := range m.options(r) {
		expected = append(expected, shown(o)...)
	}
	for _, o := range expected {
		if !slices.Contains(here.SBOptions, o) {
			return differs("mounted without %s: %v", o, here.SBOptions)
		}
	}
	for _, o := range here.SBOptions {
		name, _, _ := strings.Cut(o, "=")
		if slices.Contains(unwanted, name) && !slices.Contains(expected, o) {
			return differs("mounted with %s: %v", o, here.SBOptions)
		}
	}
	return nil
}

// statTarget joins a blocked earlier stat instead of starting another.
func (m *Manager) statTarget(ctx context.Context, e *entry, target string) (string, uint64, error) {
	if e.stat == nil {
		s := &statCall{done: make(chan struct{})}
		e.stat = s
		go func() {
			defer close(s.done)
			s.device, s.inode, s.err = m.sys.stat(target)
		}()
	}
	s := e.stat
	if err := wait(ctx, s.done); err != nil {
		return "", 0, fail(CodeDeadline, "identity-check-running", "stat of %s has not returned", target)
	}
	e.stat = nil
	if s.err != nil {
		return "", 0, &Error{Code: CodeInternal, Reason: "stat", Err: s.err}
	}
	return s.device, s.inode, nil
}
