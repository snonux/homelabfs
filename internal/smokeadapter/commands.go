package smokeadapter

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"slices"
	"strings"
	"unicode"

	"git.buetow.org/homelabfs/internal/labrunner"
)

// systemOf is what uname -s prints on m: every machine but the guest is a storage host.
func systemOf(m Machine) string {
	if m == Guest {
		return "Linux\n"
	}
	return "FreeBSD\n"
}

// CheckSystem connects and compares the machine's operating system with its role,
// so that two swapped endpoints are noticed. It changes nothing. Only after it passed
// does this transport send a command with effects to the machine.
func (t *Transport) CheckSystem(ctx context.Context, m Machine) error {
	t.checked[m] = false
	r, err := t.run(ctx, m, command{name: "system", line: "uname -s", ends: []int{0}}, nil)
	if err != nil {
		return err
	}
	if string(r.Stdout) != systemOf(m) {
		return refused("the %s says that it is %q", m, r.Stdout)
	}
	t.checked[m] = true
	return nil
}

// probeRefused is the loader's status for a probe that did not arrive as pinned, and
// probeRefusal is all that it then prints.
const (
	probeRefused = 97
	probeRefusal = "hfs-smoke-loader: not the pinned probe, not run"
)

// loader runs the probe from stdin without a file in the guest: it reads as many
// bytes as it was told, compares their SHA-256 and runs exactly those; the request
// follows them. It stands in single quotes for the login shell, so it contains no
// quote of that kind, backslash, exclamation mark or line break (csh).
const loader = `import sys,hashlib;d,n=sys.argv[1:3];b=sys.stdin.buffer.read(int(n));` +
	`hashlib.sha256(b).hexdigest()==d or print("` + probeRefusal + `") or sys.exit(97);` +
	`exec(compile(b,"smoke-probe.py","exec"),{"__name__":"__main__"})`

// probeOperations are the steps that the guest probe knows. Only the first, L01, writes
// nothing.
var probeOperations = []string{"L01", "L02", "L03", "L04", "L05", "L06", "L09"}

// RunProbe runs the plan's probe in the guest for the request's step. rootFileID is
// the inode number that the daemon gives its export's root. A nil error means that
// the probe ended and left no process: with status 0 it passed, with 10 it failed.
func (t *Transport) RunProbe(ctx context.Context, rootFileID uint64) (Result, error) {
	if rootFileID == 0 || !slices.Contains(probeOperations, t.req.Operation) {
		return Result{}, refused("no probe for %s with root inode %d", t.req.Operation, rootFileID)
	}
	seconds, err := remoteSeconds(ctx)
	if err != nil {
		return Result{}, err
	}
	if seconds < 4 {
		return Result{}, refused("%d s are too short for the probe", seconds)
	}
	req := t.req
	req.RootFileID = rootFileID
	// The probe's alarm goes off 2 s before this, so before the remote limit.
	req.Step.TimeoutSeconds = min(req.Step.TimeoutSeconds, seconds-1)
	raw, err := json.Marshal(req)
	if err != nil {
		return Result{}, refused("%w", err)
	}
	sum := sha256.Sum256(t.probe)
	c := command{name: "probe", ends: []int{0, 10, probeRefused}, effects: t.req.Operation != "L01", proof: probeEnded,
		line: fmt.Sprintf("python3 -I -c '%s' %s %d", loader, hex.EncodeToString(sum[:]), len(t.probe))}
	r, err := t.run(ctx, Guest, c, slices.Concat(t.probe, raw))
	if err != nil {
		return r, err
	}
	if r.Exit == probeRefused {
		return r, refused("the probe did not arrive as pinned and did not run")
	}
	return r, nil
}

// probeEnded accepts a probe that never began, as the loader says it, or one whose
// report says itself that no child is left. The status alone could be another
// program's.
func probeEnded(r Result) error {
	if r.Exit == probeRefused {
		if string(r.Stdout) != probeRefusal+"\n" {
			return errors.New("status 97 without the loader's own words")
		}
		return nil
	}
	report, err := exactObject(r.Stdout)
	if err != nil {
		return fmt.Errorf("it ended with status %d and without a report: %w", r.Exit, err)
	}
	var probe string
	var left []int
	if json.Unmarshal(report["probe"], &probe) != nil || probe != labrunner.SmokeProbe ||
		json.Unmarshal(report["uncertain_children"], &left) != nil || left == nil || len(left) != 0 {
		return errors.New("its report does not say that all its processes ended")
	}
	return nil
}

// exactObject reads one JSON object and nothing after it. encoding/json takes the
// last of several names that differ at most in case; here they are refused, in every
// object at any depth.
func exactObject(raw []byte) (map[string]json.RawMessage, error) {
	if err := exactNames(raw); err != nil {
		return nil, err
	}
	d := json.NewDecoder(bytes.NewReader(raw))
	var object map[string]json.RawMessage
	if err := d.Decode(&object); err != nil {
		return nil, err
	}
	if object == nil {
		return nil, errors.New("not a JSON object")
	}
	if _, err := d.Token(); err != io.EOF {
		return nil, errors.New("more than one JSON object")
	}
	return object, nil
}

// exactNames reads the first JSON value of raw and refuses a name that an object has twice.
func exactNames(raw []byte) error {
	type level struct {
		names map[string]bool // nil in an array
		value bool            // the next token is a name's value
	}
	d := json.NewDecoder(bytes.NewReader(raw))
	var open []level
	for {
		token, err := d.Token()
		if err != nil {
			return err
		}
		in := len(open) - 1
		switch {
		case token == json.Delim('}') || token == json.Delim(']'):
			open = open[:in]
		case in >= 0 && open[in].names != nil && !open[in].value:
			name, _ := token.(string)
			if open[in].names[folded(name)] {
				return fmt.Errorf("the name %.100q is there twice", name)
			}
			open[in].names[folded(name)], open[in].value = true, true
			continue
		default:
			if in >= 0 {
				open[in].value = false
			}
			if token == json.Delim('{') {
				open = append(open, level{names: map[string]bool{}})
			} else if token == json.Delim('[') {
				open = append(open, level{})
			}
		}
		if len(open) == 0 {
			return nil
		}
	}
}

// folded is the same for all names that encoding/json takes for one another.
func folded(name string) string {
	return strings.Map(func(r rune) rune {
		for {
			next := unicode.SimpleFold(r)
			if next <= r {
				return next
			}
			r = next
		}
	}, name)
}
