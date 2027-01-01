package txconformance

import (
	"errors"
	"fmt"
	"sync"

	"git.buetow.org/homelabfs/internal/fsapi"
)

// Cases returns the complete SN25 case set in a stable order.
func Cases() []Case {
	var all []Case
	for _, family := range [][]Case{renameCases(), hardlinkCases(), negativeCases(), duplicateCases(), delayedCases(), recoveryCases(), cacheCases()} {
		all = append(all, family...)
	}
	return all
}

var (
	v1 = func(p string) VolumePath { return Path(VolumeOne, p) }
	v2 = func(p string) VolumePath { return Path(VolumeTwo, p) }
)

// commit executes spec and requires COMMITTED and an oracle-equal snapshot.
func (e *Env) commit(spec fsapi.TransactionSpec, cred fsapi.Cred) (fsapi.TransactionOutcome, error) {
	out, err := e.Execute(spec, cred)
	if err != nil {
		return out, err
	}
	if err := Expect(out, fsapi.Committed, fsapi.NoFailure); err != nil {
		return out, err
	}
	return out, e.Check()
}

func (e *Env) rename(src, dst VolumePath, replacement fsapi.ReplacementPolicy) (fsapi.TransactionOutcome, error) {
	return e.commit(e.Spec(fsapi.Rename, src, dst, replacement), User)
}

func (e *Env) link(src, dst VolumePath) (fsapi.TransactionOutcome, error) {
	return e.commit(e.Spec(fsapi.Link, src, dst, fsapi.NoReplace), User)
}

func renameCases() []Case {
	return []Case{
		{"rename/file", func(e *Env) error { _, err := e.rename(v1("d/f"), v2("t/f"), fsapi.NoReplace); return err }},
		{"rename/symlink", func(e *Env) error { _, err := e.rename(v1("d/s"), v2("t/s"), fsapi.NoReplace); return err }},
		{"rename/directory", func(e *Env) error {
			if _, err := e.rename(v1("d"), v2("t/d"), fsapi.NoReplace); err != nil {
				return err
			}
			// A descendant keeps its VolumeOne home and moves on again.
			_, err := e.rename(v2("t/d/sub/x"), v1("x"), fsapi.NoReplace)
			return err
		}},
		{"rename/there-and-back", func(e *Env) error {
			// The second move edits a name whose volume is not the object's home.
			for _, name := range []string{"f", "s"} {
				home, away := v1("d/"+name), v2("t/"+name)
				if _, err := e.rename(home, away, fsapi.NoReplace); err != nil {
					return err
				}
				if _, err := e.rename(away, home, fsapi.NoReplace); err != nil {
					return fmt.Errorf("back: %w", err)
				}
			}
			return nil
		}},
		{"rename/replace", func(e *Env) error {
			out, err := e.rename(v1("d/f"), v2("t/existing"), fsapi.Replace)
			if err != nil {
				return err
			}
			if out.Result.Replaced == nil {
				return errors.New("file replacement reported no replaced object")
			}
			_, err = e.rename(v1("d/sub"), v2("t/emptydir"), fsapi.Replace)
			return err
		}},
		{"rename/replace-one-of-two-names", func(e *Env) error {
			// The replaced file lives on under its other name with one link less, and the moved one keeps its own mode.
			// A target without ordinary changes shows only the first half: its files have one mode.
			aliases, err := e.Aliases()
			if err == nil {
				moved, _ := e.Oracle.Lookup(v1("d/f"))
				if err := aliases.Chmod(v1("d/f"), 0o640, User); err != nil {
					return err
				}
				e.Oracle.Chmodded(moved, 0o640)
			} else if !errors.Is(err, ErrSkip) {
				return err
			}
			if _, err := e.link(v2("t/existing"), v1("d/second")); err != nil {
				return err
			}
			_, err = e.rename(v1("d/f"), v2("t/existing"), fsapi.Replace)
			return err
		}},
	}
}

func hardlinkCases() []Case {
	return []Case{
		{"hardlink/shared-bytes-metadata", sharedBytesMetadata},
		{"hardlink/locks", sharedLocks},
		{"hardlink/open-unlink", openUnlink},
		{"hardlink/same-object-rename-noop", func(e *Env) error {
			if _, err := e.link(v1("d/f"), v2("t/g")); err != nil {
				return err
			}
			out, err := e.rename(v1("d/f"), v2("t/g"), fsapi.Replace)
			if err == nil && out.Result.Replaced != nil {
				err = errors.New("same-object rename reported a replacement")
			}
			return err
		}},
	}
}

// linkedAliases links VolumeOne d/f as VolumeTwo t/g and returns the aliases.
func (e *Env) linkedAliases() (AliasOps, fsapi.ObjectID, error) {
	if _, err := e.link(v1("d/f"), v2("t/g")); err != nil {
		return nil, fsapi.ObjectID{}, err
	}
	object, _ := e.Oracle.Lookup(v1("d/f"))
	aliases, err := e.Aliases()
	return aliases, object, err
}

func (e *Env) write(aliases AliasOps, object fsapi.ObjectID, p VolumePath, data string) error {
	if err := aliases.Write(p, []byte(data), User); err != nil {
		return fmt.Errorf("write %s: %w", p.Path, err)
	}
	e.Oracle.Wrote(object, []byte(data))
	return nil
}

func expectBytes(read func() ([]byte, error), want, what string) error {
	got, err := read()
	if err != nil {
		return fmt.Errorf("%s: %w", what, err)
	}
	if string(got) != want {
		return fmt.Errorf("%s read %q, want %q (stale alias)", what, got, want)
	}
	return nil
}

func reader(aliases AliasOps, p VolumePath) func() ([]byte, error) {
	return func() ([]byte, error) { return aliases.Read(p, User) }
}

func sharedBytesMetadata(e *Env) error {
	aliases, object, err := e.linkedAliases()
	if err != nil {
		return err
	}
	if err := e.write(aliases, object, v2("t/g"), "gamma"); err != nil {
		return err
	}
	if err := expectBytes(reader(aliases, v1("d/f")), "gamma", "other name"); err != nil {
		return err
	}
	if err := aliases.Chmod(v1("d/f"), 0o600, User); err != nil {
		return err
	}
	e.Oracle.Chmodded(object, 0o600)
	return e.Check()
}

func sharedLocks(e *Env) error {
	aliases, _, err := e.linkedAliases()
	if err != nil {
		return err
	}
	if err := aliases.Lock(v1("d/f"), 1); err != nil {
		return err
	}
	if err := aliases.Lock(v2("t/g"), 2); !errors.Is(err, fsapi.WouldBlock) {
		return fmt.Errorf("lock through the other name: got %v, want WOULD_BLOCK", err)
	}
	if err := aliases.Unlock(v1("d/f"), 1); err != nil {
		return err
	}
	if err := aliases.Lock(v2("t/g"), 2); err != nil {
		return fmt.Errorf("lock after release: %w", err)
	}
	return aliases.Unlock(v2("t/g"), 2)
}

func openUnlink(e *Env) error {
	aliases, object, err := e.linkedAliases()
	if err != nil {
		return err
	}
	handle, err := aliases.Open(v1("d/f"), User)
	if err != nil {
		return err
	}
	e.Oracle.Pinned(object)
	for _, p := range []VolumePath{v1("d/f"), v2("t/g")} {
		if err := aliases.Unlink(p, User); err != nil {
			return fmt.Errorf("unlink %s: %w", p.Path, err)
		}
		e.Oracle.Unlinked(p)
	}
	if err := e.Check(); err != nil {
		return err
	}
	if err := expectBytes(func() ([]byte, error) { return aliases.ReadHandle(handle) }, "alpha", "open-unlinked handle"); err != nil {
		return err
	}
	if err := aliases.Close(handle); err != nil {
		return err
	}
	e.Oracle.Unpinned(object)
	return e.Check()
}

type rejection struct {
	name string
	code fsapi.TransactionCode
	spec func(*Env) fsapi.TransactionSpec
	cred fsapi.Cred
}

// rejected executes each rejection twice: the first reply consumes the ID
// with a protected rejection, the retry must return it unchanged, and the
// visible state must not change.
func (e *Env) rejected(cases []rejection) error {
	for _, r := range cases {
		spec := r.spec(e)
		for range 2 {
			out, err := e.Execute(spec, r.cred)
			if err != nil {
				return fmt.Errorf("%s: %w", r.name, err)
			}
			if err := Expect(out, fsapi.Rejected, r.code); err != nil || !out.Claimed {
				return fmt.Errorf("%s: %v (claimed %t)", r.name, err, out.Claimed)
			}
		}
		if err := e.Check(); err != nil {
			return fmt.Errorf("%s: %w", r.name, err)
		}
	}
	return nil
}

func plain(op fsapi.NamespaceOperation, src, dst VolumePath, replacement fsapi.ReplacementPolicy) func(*Env) fsapi.TransactionSpec {
	return func(e *Env) fsapi.TransactionSpec { return e.Spec(op, src, dst, replacement) }
}

func negativeCases() []Case {
	return []Case{
		{"negatives/rejections", func(e *Env) error { return e.rejected(rejections()) }},
		{"negatives/cross-volume-cycle", func(e *Env) error {
			if _, err := e.rename(v1("d"), v2("t/d"), fsapi.NoReplace); err != nil {
				return err
			}
			return e.rejected([]rejection{{"cycle", fsapi.CycleOrRoot, plain(fsapi.Rename, v2("t"), v2("t/d/sub/t"), fsapi.NoReplace), User}})
		}},
		{"negatives/expectations", func(e *Env) error { return e.rejected(expectations()) }},
		{"negatives/permissions", permissions},
		{"negatives/another-user", func(e *Env) error {
			return e.rejected([]rejection{{"without parent write", fsapi.AccessDenied, plain(fsapi.Rename, v1("d/f"), v2("t/f"), fsapi.NoReplace), Other}})
		}},
		{"negatives/read-only-views", readOnlyViews},
	}
}

func rejections() []rejection {
	r, l := fsapi.Rename, fsapi.Link
	return []rejection{
		{"missing source", fsapi.MissingObject, plain(r, v1("d/nope"), v2("t/n"), fsapi.NoReplace), User},
		{"missing destination parent", fsapi.MissingObject, plain(r, v1("d/f"), v2("nope/f"), fsapi.NoReplace), User},
		{"no_replace onto existing", fsapi.DestinationExists, plain(r, v1("d/f"), v2("t/existing"), fsapi.NoReplace), User},
		{"link onto existing", fsapi.DestinationExists, plain(l, v1("d/f"), v2("t/existing"), fsapi.NoReplace), User},
		{"file onto directory", fsapi.DestinationExists, plain(r, v1("d/f"), v2("t/emptydir"), fsapi.Replace), User},
		{"directory onto file", fsapi.DestinationExists, plain(r, v1("d/sub"), v2("t/existing"), fsapi.Replace), User},
		{"directory onto nonempty", fsapi.DirectoryNotEmpty, plain(r, v1("d/sub"), v2("t/full"), fsapi.Replace), User},
		{"link a directory", fsapi.UnsupportedOperation, plain(l, v1("d/sub"), v2("t/l"), fsapi.NoReplace), User},
		{"link a symlink", fsapi.UnsupportedOperation, plain(l, v1("d/s"), v2("t/l"), fsapi.NoReplace), User},
		{"intermediate symlink", fsapi.InvalidInput, plain(r, v1("lnk/f"), v2("t/f"), fsapi.NoReplace), User},
		{"into own descendant", fsapi.CycleOrRoot, plain(r, v1("d"), v1("d/sub/d"), fsapi.NoReplace), User},
	}
}

// expectations are the rejections of what a request can say beyond its two paths.
func expectations() []rejection {
	r := fsapi.Rename
	return []rejection{
		{"view of another volume", fsapi.InvalidInput, func(e *Env) fsapi.TransactionSpec {
			spec := e.Spec(r, v1("d/f"), v2("t/f"), fsapi.NoReplace)
			spec.Source.View = spec.Destination.View
			return spec
		}, User},
		{"stale expected source", fsapi.RevisionConflict, func(e *Env) fsapi.TransactionSpec {
			spec := e.Spec(r, v1("d/f"), v2("t/f"), fsapi.NoReplace)
			other, _ := e.Oracle.Lookup(v2("t/existing"))
			spec.ExpectedSource = fsapi.ExpectedObject{Set: true, Value: other}
			return spec
		}, User},
		{"another source parent", fsapi.RevisionConflict, func(e *Env) fsapi.TransactionSpec {
			spec := e.Spec(r, v1("d/f"), v2("t/f"), fsapi.NoReplace)
			other, _ := e.Oracle.Lookup(v1("d/sub"))
			spec.Version, spec.SourceParentObject = fsapi.TransactionVersionParents, fsapi.ExpectedObject{Set: true, Value: other}
			return spec
		}, User},
		{"another destination parent", fsapi.RevisionConflict, func(e *Env) fsapi.TransactionSpec {
			spec := e.Spec(r, v1("d/f"), v2("t/f"), fsapi.NoReplace)
			other, _ := e.Oracle.Lookup(v2("t/full"))
			spec.Version, spec.DestinationParentObject = fsapi.TransactionVersionParents, fsapi.ExpectedObject{Set: true, Value: other}
			return spec
		}, User},
		{"stale parent revision", fsapi.RevisionConflict, func(e *Env) fsapi.TransactionSpec {
			spec := e.Spec(r, v1("d/f"), v2("t/f"), fsapi.NoReplace)
			spec.SourceParent = fsapi.ExpectedRevision{Set: true, Value: 1 << 40}
			return spec
		}, User},
	}
}

func readOnly(op fsapi.NamespaceOperation, src, dst VolumePath, source bool) func(*Env) fsapi.TransactionSpec {
	return func(e *Env) fsapi.TransactionSpec {
		spec := e.Spec(op, src, dst, fsapi.NoReplace)
		if source {
			e.ReadOnly(&spec.Source)
		} else {
			e.ReadOnly(&spec.Destination)
		}
		return spec
	}
}

func permissions(e *Env) error {
	if rooted, ok := e.Target.(Rooted); ok {
		if err := rooted.AllRights(); err != nil {
			return err
		}
	}
	return e.rejected([]rejection{
		{"source parent not writable", fsapi.AccessDenied, plain(fsapi.Rename, v1("locked/k"), v2("t/k"), fsapi.NoReplace), User},
		{"link a foreign 0600 file", fsapi.AccessDenied, plain(fsapi.Link, v1("d/foreign"), v2("t/l"), fsapi.NoReplace), User},
	})
}

func readOnlyViews(e *Env) error {
	r, l := fsapi.Rename, fsapi.Link
	err := e.rejected([]rejection{
		{"rename from a read-only view", fsapi.ReadOnlyView, readOnly(r, v1("d/f"), v2("t/f"), true), User},
		{"link into a read-only view", fsapi.ReadOnlyView, readOnly(l, v1("d/f"), v2("t/l"), false), User},
	})
	if err != nil {
		return err
	}
	// A read-only source view may supply a regular file for Link.
	_, err = e.commit(readOnly(l, v1("d/f"), v2("t/l"), true)(e), User)
	return err
}

func duplicateCases() []Case {
	return []Case{
		{"duplicates/same-id-retry", sameIDRetry},
		{"duplicates/retry-after-back", retryAfterBack},
		{"duplicates/id-conflict", func(e *Env) error {
			spec := e.Spec(fsapi.Rename, v1("d/f"), v2("t/a"), fsapi.NoReplace)
			if _, err := e.commit(spec, User); err != nil {
				return err
			}
			spec.Destination.Components = []string{"t", "b"}
			out, err := e.Execute(spec, User)
			if err != nil {
				return err
			}
			return Expect(out, fsapi.Rejected, fsapi.IDConflict)
		}},
		{"duplicates/concurrent-origins", concurrentOrigins},
		{"duplicates/unknown-and-retired", unknownAndRetired},
	}
}

func sameIDRetry(e *Env) error {
	spec := e.Spec(fsapi.Rename, v1("d/f"), v2("t/f"), fsapi.NoReplace)
	if _, err := e.commit(spec, User); err != nil {
		return err
	}
	// The source is gone now; the retry must still return the recorded result.
	for range 2 {
		if _, err := e.Execute(spec, User); err != nil {
			return fmt.Errorf("retry: %w", err)
		}
		if _, err := e.Status(spec); err != nil {
			return fmt.Errorf("status: %w", err)
		}
	}
	return e.Check()
}

// retryAfterBack repeats a request whose source is there again, so that it could run a second time. The file belongs to another user and keeps
// its owner and mode.
func retryAfterBack(e *Env) error {
	first := e.Spec(fsapi.Rename, v1("d/foreign"), v2("t/foreign"), fsapi.NoReplace)
	if _, err := e.commit(first, User); err != nil {
		return err
	}
	if _, err := e.rename(v2("t/foreign"), v1("d/foreign"), fsapi.NoReplace); err != nil {
		return fmt.Errorf("back: %w", err)
	}
	if _, err := e.commit(first, User); err != nil {
		return fmt.Errorf("retry: %w", err)
	}
	return nil
}

// concurrentOrigins submits one ID with two different intents at once, as two
// origins would; exactly one claim wins and the other gets ID_CONFLICT.
func concurrentOrigins(e *Env) error {
	a := e.Spec(fsapi.Rename, v1("d/f"), v2("t/a"), fsapi.NoReplace)
	b := a
	b.Destination.Components = []string{"t", "b"}
	type sent struct {
		c        *fsapi.Completion[fsapi.TransactionOutcome]
		original fsapi.OriginalRequest
		err      error
	}
	var group sync.WaitGroup
	replies := make([]sent, 2)
	for i, spec := range []fsapi.TransactionSpec{a, b} {
		group.Go(func() {
			c, original, err := e.Submit(spec, User)
			replies[i] = sent{c, original, err}
		})
	}
	group.Wait()
	committed := 0
	for _, r := range replies {
		if r.err != nil {
			return r.err
		}
		out, err := e.Await(r.c, r.original)
		if err != nil {
			return err
		}
		if out.State == fsapi.Committed {
			committed++
		} else if err := Expect(out, fsapi.Rejected, fsapi.IDConflict); err != nil {
			return err
		}
	}
	if committed != 1 {
		return fmt.Errorf("%d of two same-ID origins committed, want exactly 1", committed)
	}
	return e.Check()
}

func unknownAndRetired(e *Env) error {
	unknown := e.Spec(fsapi.Rename, v1("d/f"), v2("t/u"), fsapi.NoReplace)
	unknown.ID.Number = 99
	for _, call := range []func(fsapi.TransactionSpec) (fsapi.TransactionOutcome, error){e.Status, e.Cancel} {
		out, err := call(unknown)
		if err != nil {
			return err
		}
		if err := Expect(out, fsapi.Rejected, fsapi.UnknownID); err != nil {
			return err
		}
	}
	if err := e.Check(); err != nil {
		return fmt.Errorf("status/cancel executed an unknown ID: %w", err)
	}
	spec := e.Spec(fsapi.Rename, v1("d/f"), v2("t/f"), fsapi.NoReplace)
	if _, err := e.commit(spec, User); err != nil {
		return err
	}
	return e.retire(spec)
}

// retire advances the floor over spec and requires RETIRED_ID afterwards.
func (e *Env) retire(spec fsapi.TransactionSpec) error {
	request, err := fsapi.NewRetirementRequest(e.session, spec.ID.Number, false)
	if err != nil {
		return err
	}
	floor, err := wait(e, e.Target.RetireSession(request))
	if err != nil {
		return err
	}
	if floor.State != fsapi.SessionReady || floor.RetiredThrough < spec.ID.Number {
		return fmt.Errorf("retirement: state %d floor %d", floor.State, floor.RetiredThrough)
	}
	for _, call := range []func(fsapi.TransactionSpec) (fsapi.TransactionOutcome, error){func(s fsapi.TransactionSpec) (fsapi.TransactionOutcome, error) { return e.Execute(s, User) }, e.Status} {
		out, err := call(spec)
		if err != nil {
			return err
		}
		if err := Expect(out, fsapi.RetiredID, fsapi.NoFailure); err != nil {
			return err
		}
	}
	return e.Check()
}
