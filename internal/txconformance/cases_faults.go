package txconformance

import (
	"errors"
	"fmt"

	"git.buetow.org/homelabfs/internal/fsapi"
)

func done(c *fsapi.Completion[fsapi.TransactionOutcome]) bool {
	select {
	case <-c.Done():
		return true
	default:
		return false
	}
}

// held submits spec while apply is held and checks it stays invisible.
func (e *Env) held(faults Faults, spec fsapi.TransactionSpec) (*fsapi.Completion[fsapi.TransactionOutcome], fsapi.OriginalRequest, error) {
	faults.HoldApply()
	c, original, err := e.Submit(spec, User)
	if err != nil {
		return nil, original, err
	}
	if done(c) {
		out, _ := e.Await(c, original)
		return nil, original, fmt.Errorf("held request completed early: %s", describe(out))
	}
	status, err := e.Status(spec)
	if err != nil {
		return nil, original, err
	}
	if status.State != fsapi.Pending {
		return nil, original, fmt.Errorf("held request status %s, want PENDING", describe(status))
	}
	return c, original, e.Check()
}

func delayedCases() []Case {
	return []Case{
		{"delayed-apply/held-commit-invisible", heldCommitInvisible},
		{"delayed-apply/cancel-before-commit", cancelBeforeCommit},
		{"delayed-apply/cancel-after-commit", func(e *Env) error {
			spec := e.Spec(fsapi.Rename, v1("d/f"), v2("t/f"), fsapi.NoReplace)
			if _, err := e.commit(spec, User); err != nil {
				return err
			}
			out, err := e.Cancel(spec)
			if err != nil {
				return err
			}
			return Expect(out, fsapi.Committed, fsapi.NoFailure)
		}},
	}
}

// heldCommitInvisible holds a cross-volume directory move: neither the source
// removal nor the destination install may be visible before COMMIT, and a
// same-ID retry joins the claim instead of executing again.
func heldCommitInvisible(e *Env) error {
	faults, err := e.Faults()
	if err != nil {
		return err
	}
	spec := e.Spec(fsapi.Rename, v1("d"), v2("t/d"), fsapi.NoReplace)
	first, original, err := e.held(faults, spec)
	if err != nil {
		return err
	}
	retry, _, err := e.Submit(spec, User)
	if err != nil {
		return err
	}
	if done(retry) {
		return errors.New("same-ID retry of a held request completed early")
	}
	if err := faults.ReleaseApply(); err != nil {
		return err
	}
	for _, c := range []*fsapi.Completion[fsapi.TransactionOutcome]{first, retry} {
		out, err := e.Await(c, original)
		if err != nil {
			return err
		}
		if err := Expect(out, fsapi.Committed, fsapi.NoFailure); err != nil {
			return err
		}
	}
	return e.Check()
}

func cancelBeforeCommit(e *Env) error {
	faults, err := e.Faults()
	if err != nil {
		return err
	}
	spec := e.Spec(fsapi.Rename, v1("d/f"), v2("t/f"), fsapi.NoReplace)
	c, original, err := e.held(faults, spec)
	if err != nil {
		return err
	}
	out, err := e.Cancel(spec)
	if err != nil {
		return err
	}
	if err := Expect(out, fsapi.Aborted, fsapi.AbortRequested); err != nil {
		return err
	}
	if out, err = e.Await(c, original); err != nil {
		return err
	}
	if err := Expect(out, fsapi.Aborted, fsapi.AbortRequested); err != nil {
		return fmt.Errorf("held completion: %w", err)
	}
	if err := faults.ReleaseApply(); err != nil {
		return err
	}
	if out, err = e.Execute(spec, User); err != nil {
		return err
	}
	if err := Expect(out, fsapi.Aborted, fsapi.AbortRequested); err != nil {
		return err
	}
	return e.Check()
}

func recoveryCases() []Case {
	return []Case{{"closure-recovery/crash-after-decision", crashAfterDecision}}
}

// crashAfterDecision crashes a cross-home directory move after its protected
// COMMIT and before every participant installed. The lost reply is uncertainty,
// never UNKNOWN_ID or rollback; recovery installs the whole decision once.
func crashAfterDecision(e *Env) error {
	faults, err := e.Faults()
	if err != nil {
		return err
	}
	faults.CrashAfterDecision()
	spec := e.Spec(fsapi.Rename, v1("d"), v2("t/d"), fsapi.NoReplace)
	out, err := e.Execute(spec, User)
	if err != nil {
		return err
	}
	if out.State != fsapi.Indeterminate {
		return fmt.Errorf("reply across the crash: %s, want INDETERMINATE", describe(out))
	}
	if err := e.whileDown(spec); err != nil {
		return err
	}
	if err := faults.Restart(); err != nil {
		return err
	}
	for _, call := range []func(fsapi.TransactionSpec) (fsapi.TransactionOutcome, error){e.Status, func(s fsapi.TransactionSpec) (fsapi.TransactionOutcome, error) { return e.Execute(s, User) }} {
		if out, err = call(spec); err != nil {
			return err
		}
		if err := Expect(out, fsapi.Committed, fsapi.NoFailure); err != nil {
			return err
		}
		if err := e.Check(); err != nil {
			return err
		}
	}
	return nil
}

// whileDown requires INDETERMINATE(MISSING_AUTHORITY) from GetStatus, a
// same-ID Execute and Cancel while the anchor is down. None may execute,
// abort or report the ID as unknown.
func (e *Env) whileDown(spec fsapi.TransactionSpec) error {
	calls := map[string]func(fsapi.TransactionSpec) (fsapi.TransactionOutcome, error){
		"status": e.Status, "cancel": e.Cancel,
		"execute": func(s fsapi.TransactionSpec) (fsapi.TransactionOutcome, error) { return e.Execute(s, User) },
	}
	for name, call := range calls {
		out, err := call(spec)
		if err != nil {
			return err
		}
		if out.State != fsapi.Indeterminate || out.Uncertainty != fsapi.MissingAuthority {
			return fmt.Errorf("%s while down: %s, want INDETERMINATE(MISSING_AUTHORITY)", name, describe(out))
		}
	}
	return nil
}

func cacheCases() []Case {
	return []Case{
		{"cache/alias-write-coherence", aliasWriteCoherence},
		{"cache/mmap-across-restart", mmapAcrossRestart},
	}
}

func aliasWriteCoherence(e *Env) error {
	aliases, object, err := e.linkedAliases()
	if err != nil {
		return err
	}
	// Warm both mounts' caches before writing through each name in turn.
	for _, p := range []VolumePath{v1("d/f"), v2("t/g")} {
		if err := expectBytes(reader(aliases, p), "alpha", "warm "+p.Path); err != nil {
			return err
		}
	}
	steps := []struct{ via, other VolumePath }{{v2("t/g"), v1("d/f")}, {v1("d/f"), v2("t/g")}}
	for i, step := range steps {
		data := fmt.Sprintf("write-%d", i)
		if err := e.write(aliases, object, step.via, data); err != nil {
			return err
		}
		if err := expectBytes(reader(aliases, step.other), data, "alias "+step.other.Path); err != nil {
			return err
		}
	}
	return e.Check()
}

// mmapAcrossRestart keeps a mapping of one name across writes through the
// other mount and across a service restart.
func mmapAcrossRestart(e *Env) error {
	faults, err := e.Faults()
	if err != nil {
		return err
	}
	aliases, object, err := e.linkedAliases()
	if err != nil {
		return err
	}
	mapping, err := aliases.Map(v1("d/f"), User)
	if err != nil {
		return err
	}
	e.Oracle.Pinned(object)
	mapped := func() ([]byte, error) { return aliases.ReadHandle(mapping) }
	if err := expectBytes(mapped, "alpha", "mapping"); err != nil {
		return err
	}
	if err := e.write(aliases, object, v2("t/g"), "gamma"); err != nil {
		return err
	}
	if err := expectBytes(mapped, "gamma", "mapping after alias write"); err != nil {
		return err
	}
	if err := faults.Restart(); err != nil {
		return err
	}
	if err := e.write(aliases, object, v2("t/g"), "omega"); err != nil {
		return err
	}
	for what, read := range map[string]func() ([]byte, error){"mapping after restart": mapped, "name after restart": reader(aliases, v1("d/f"))} {
		if err := expectBytes(read, "omega", what); err != nil {
			return err
		}
	}
	if err := aliases.Close(mapping); err != nil {
		return err
	}
	e.Oracle.Unpinned(object)
	return e.Check()
}
