package canary

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"git.buetow.org/homelabfs/internal/admin"
	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/labrunner/powercycle"
	"git.buetow.org/homelabfs/internal/recovery/exclusion"
)

// check looks at what a step said, or for a step "here" at what is kept. It gives the values that later scripts need.
type check func(r *Runner, out []byte) (map[string]string, error)

var checks = map[string]check{
	"up":             word1("up"),
	"json":           isJSON,
	"oracle":         oracle,
	"launch":         launchOfA,
	"owner":          owner,
	"clock":          isNow,
	"guids-a":        guids("a"),
	"guids-b":        guids("b"),
	"guids-c":        guids("c"),
	"authority":      firstAuthority,
	"registered":     registered,
	"open":           open,
	"unblocked":      unblocked(2),
	"unblocked-b":    unblocked(1),
	"attempt-before": attemptBefore,
	"attempt-new":    attemptNew,
	"begun":          begun,
	"asks":           asks,
	"finished":       finished,
	"count":          count,
	"copied-b":       copied(1),
	"copied-c":       copied(2),
	"base":           baseFiles,
	"moved":          moved,
	"allowlist":      allowlist,
	"held":           phase("HELD"),
	"captured":       phase("RELEASED"),
	"forgotten":      forgotten,
	"signer":         hexOf("signer"),
	"sums":           hexOf("sums_sha256"),
	"compare":        compare,
	"no-copies":      noCopies,
}

func fails(format string, a ...any) error {
	return fmt.Errorf("%w: "+format, append([]any{ErrFail}, a...)...)
}

// word1 wants that word as the last line.
func word1(want string) check {
	return func(_ *Runner, out []byte) (map[string]string, error) {
		lines := strings.Split(strings.TrimSpace(string(out)), "\n")
		if lines[len(lines)-1] == "died" {
			return nil, fails("a program met an error that it does not expect: %s", tail(out))
		}
		if lines[len(lines)-1] != want {
			return nil, fmt.Errorf("it says %q", tail(out))
		}
		return nil, nil
	}
}

func isJSON(_ *Runner, out []byte) (map[string]string, error) {
	if !json.Valid(out) || !bytes.HasSuffix(out, []byte("\n")) {
		return nil, errors.New("this is no whole JSON")
	}
	return nil, nil
}

const clockSeconds = 30

func isNow(r *Runner, out []byte) (map[string]string, error) {
	n, err := strconv.ParseInt(strings.TrimSpace(string(out)), 10, 64)
	if err != nil {
		return nil, err
	}
	if off := r.Now().Sub(time.Unix(n, 0)); off > clockSeconds*time.Second || off < -clockSeconds*time.Second {
		return nil, fmt.Errorf("its clock is %v away from the one here", off.Round(time.Second))
	}
	return nil, nil
}

var decimal = regexp.MustCompile(`^[1-9][0-9]{0,19}$`)

// guids are the three lines "ROLE GUID ENCRYPTIONROOT" of a node.
func guids(node string) check {
	return func(_ *Runner, out []byte) (map[string]string, error) {
		values := map[string]string{}
		for line := range strings.Lines(string(out)) {
			f := strings.Fields(line)
			if len(f) != 3 || !slices.Contains(roles, f[0]) || !decimal.MatchString(f[1]) || !word.MatchString(f[2]) {
				return nil, fmt.Errorf("%q is no dataset", line)
			}
			values["guid_"+node+"_"+f[0]], values["root_"+node+"_"+f[0]] = f[1], f[2]
		}
		if len(values) != 2*len(roles) {
			return nil, fmt.Errorf("not every dataset is there: %v", values)
		}
		return values, nil
	}
}

func firstAuthority(r *Runner, out []byte) (map[string]string, error) {
	a, err := record.DecodeNormalAuthority(out)
	if err != nil {
		return nil, err
	}
	hash, err := record.NormalAuthorityHash(a)
	if err != nil {
		return nil, err
	}
	s := r.Site
	if a.Cluster.String() != s.Cluster || len(a.Volumes) != 1 || a.Volumes[0].Volume.String() != s.Volume || a.Sequencer.Node.String() != s.Nodes[0].ID || a.OwnerPartner.Node.String() != s.Nodes[1].ID {
		return nil, fails("the authority is not of this cluster, volume, A and B: %+v", a)
	}
	return map[string]string{"authority": hex.EncodeToString(hash[:]), "closure": a.Closure.String()}, nil
}

func registered(r *Runner, out []byte) (map[string]string, error) {
	var is struct {
		Hash string `json:"authority_hash"`
	}
	if err := json.Unmarshal(out, &is); err != nil {
		return nil, err
	}
	if want := r.value("authority"); is.Hash != want {
		return nil, fails("etcd has the authority %q, and A wrote %s", is.Hash, want)
	}
	return nil, nil
}

func (r *Runner) value(name string) string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.state.Values[name]
}

func lagOf(out []byte) (admin.ReplicationLag, error) {
	var a admin.Response
	if err := json.Unmarshal(out, &a); err != nil {
		return admin.ReplicationLag{}, fmt.Errorf("no status: %w", err)
	}
	if a.Error != "" || a.ReplicationLag == nil {
		return admin.ReplicationLag{}, fmt.Errorf("no status: %q", a.Error)
	}
	return *a.ReplicationLag, nil
}

func open(_ *Runner, out []byte) (map[string]string, error) {
	lag, err := lagOf(out)
	switch {
	case err != nil:
		return nil, err
	case lag.NotInstalled != nil:
		return nil, fmt.Errorf("it has no authority yet: %+v", *lag.NotInstalled)
	case lag.EtcdGate == nil || lag.EtcdGate.State != "OPEN":
		return nil, fmt.Errorf("its etcd gate is not open: %+v", lag.EtcdGate)
	}
	return nil, nil
}

// unblocked is the plan of a takeover from A, asked at the node with that number.
func unblocked(at int) check {
	return func(r *Runner, out []byte) (map[string]string, error) {
		var p admin.TakeoverPlan
		if err := json.Unmarshal(out, &p); err != nil {
			return nil, fmt.Errorf("no plan of a takeover: %w", err)
		}
		if len(p.Blocks) != 0 {
			return nil, fmt.Errorf("blocked: %+v", p.Blocks)
		}
		f, n := p.Found, r.Site.Nodes
		if f.A == nil || f.B == nil || !f.Installed {
			return nil, errors.New("it does not say who A and B are")
		}
		if f.A.Node != n[0].ID || f.B.Node != n[1].ID || f.Node != n[at].ID {
			return nil, fails("the roles are not those of the site: A %s, B %s, asked at %s", f.A.Node, f.B.Node, f.Node)
		}
		return nil, nil
	}
}

func controller(out []byte) (admin.TakeoverController, error) {
	lag, err := lagOf(out)
	if err != nil {
		return admin.TakeoverController{}, err
	}
	if lag.Takeover == nil {
		return admin.TakeoverController{}, errors.New("it says nothing of takeovers")
	}
	if c := lag.Takeover.Controller; c != nil {
		return *c, nil
	}
	return admin.TakeoverController{}, nil
}

const none = "none"

func attemptBefore(r *Runner, out []byte) (map[string]string, error) {
	c, err := controller(out)
	if err != nil {
		return nil, err
	}
	if c.Attempt != "" && !c.Over || c.State == "LOG_UNREADABLE" {
		return nil, fails("a takeover is at work already: %s %s", c.Attempt, c.State)
	}
	if c.Attempt == "" {
		c.Attempt = none
	}
	values := map[string]string{"attempt_before": c.Attempt}
	lag, err := lagOf(out)
	if err != nil {
		return nil, err
	}
	for _, e := range lag.Entries {
		if e.ReplicaNode == r.Site.Nodes[0].ID && e.ReplicaIncarnation != "" {
			values["incarnation_a"] = e.ReplicaIncarnation
		}
	}
	if values["incarnation_a"] == "" {
		return nil, errors.New("it does not say in which launch A is")
	}
	return values, nil
}

func attemptNew(r *Runner, out []byte) (map[string]string, error) {
	c, err := controller(out)
	if err != nil {
		return nil, err
	}
	if c.Attempt == "" || c.Attempt == r.value("attempt_before") {
		return nil, errors.New("no attempt has begun")
	}
	return map[string]string{"attempt": c.Attempt}, nil
}

func begun(_ *Runner, out []byte) (map[string]string, error) {
	var a admin.TakeoverReply
	if err := json.Unmarshal(out, &a); err != nil {
		return nil, err
	}
	if a.Attempt == "" {
		return nil, fmt.Errorf("refused: %+v", a.Refused)
	}
	return map[string]string{"attempt": a.Attempt}, nil
}

// ofAttempt is what C says of the attempt of this run. It ends the exercise if that ended otherwise, or asks for a stop of anything but A's guest.
func (r *Runner) ofAttempt(out []byte) (admin.TakeoverController, error) {
	c, err := controller(out)
	if err != nil {
		return c, err
	}
	if want := r.value("attempt"); c.Attempt != want {
		return c, fmt.Errorf("node C speaks of the attempt %q, and this one is %s", c.Attempt, want)
	}
	if c.Over && c.State != "FINISHED" {
		return c, fails("the takeover ended as %s: %s", c.State, c.Detail)
	}
	if a := c.Approval; a != nil && a.Stop && (a.Node != r.Site.Nodes[0].ID || a.Launch != r.value("launch_a")) {
		return c, fails("the takeover wants the guest of node %s stopped in launch %s, and A's is %s. Do not approve it", a.Node, a.Launch, r.value("launch_a"))
	}
	return c, nil
}

func asks(r *Runner, out []byte) (map[string]string, error) {
	c, err := r.ofAttempt(out)
	if err != nil {
		return nil, err
	}
	if c.Over {
		return nil, fails("the takeover has ended before anybody looked whether the pair is quiet")
	}
	if c.Approval == nil {
		return nil, fmt.Errorf("%s %s: %s", c.Step, c.State, c.Detail)
	}
	return nil, nil
}

func finished(r *Runner, out []byte) (map[string]string, error) {
	c, err := r.ofAttempt(out)
	if err != nil {
		return nil, err
	}
	if !c.Over {
		if a := c.Approval; a != nil {
			return nil, fmt.Errorf("%s %s: it waits for %s, VM %s, launch %s, stop %v %s", c.Step, c.State, a.File, a.VM, a.Launch, a.Stop, a.Refused)
		}
		return nil, fmt.Errorf("%s %s: %s %s", c.Step, c.State, c.Detail, c.Needs)
	}
	return nil, nil
}

func count(_ *Runner, out []byte) (map[string]string, error) {
	text := strings.TrimSpace(string(out))
	if _, err := strconv.ParseUint(text, 10, 32); err != nil {
		return nil, err
	}
	return map[string]string{"rounds": text}, nil
}

// copied holds once the node with that number has nothing owed, to A in its new launch neither.
func copied(at int) check {
	return func(r *Runner, out []byte) (map[string]string, error) {
		lag, err := lagOf(out)
		if err != nil {
			return nil, err
		}
		n := r.Site.Nodes
		if holds := powercycle.Holds(lag, n[at].ID, []string{n[0].ID, n[3-at].ID}); len(holds) != 0 {
			return nil, fmt.Errorf("not every copy is there: %v", holds)
		}
		for _, e := range lag.Entries {
			if e.ReplicaNode == n[0].ID && e.ReplicaIncarnation == r.value("incarnation_a") {
				return nil, errors.New("what it says of A is from before the cut")
			}
		}
		return nil, nil
	}
}

// launchOfA is the launch file of A's guest.
func launchOfA(r *Runner, out []byte) (map[string]string, error) {
	node, err := fsapi.ParseUUID(r.Site.Nodes[0].ID)
	if err != nil {
		return nil, err
	}
	g, err := exclusion.DecodeGuest(out, node)
	return map[string]string{"launch_a": g.Launch.Launch.String()}, err
}

func owner(_ *Runner, out []byte) (map[string]string, error) {
	if is := strings.TrimSpace(string(out)); is != "runs" && is != "ended" && is != "unseen" {
		return nil, fmt.Errorf("it says %q", is)
	}
	return nil, nil
}

// oracle is the list of the client, which has to have all that the tree of this attempt is to show.
func oracle(r *Runner, out []byte) (map[string]string, error) {
	all := map[string]seenFile{}
	if err := json.Unmarshal(out, &all); err != nil {
		return nil, err
	}
	top := fmt.Sprintf("tree-%d/", r.plan.Attempt)
	at := func(name string) seenFile { return all[top+name] }
	for what, is := range map[string]bool{
		"a file of two names": at("again").Same == top+"again" && at("deep/random").Same == top+"again" && at("deep/random").UID == 1234 && at("deep/random").GID == 5678,
		"a set-user-ID file":  at("tool").Mode == 0o4755,
		"a symbolic link":     at("away").Kind == "symlink" && at("away").Target == "../../etc/passwd",
		"a sticky directory":  at("deep/er").Kind == "directory" && at("deep/er").Mode == 0o1770 && at("deep/er").Modified == 1e18,
		"a hole":              at("deep/er/holes").SHA256 == holes,
		"a set time":          at("empty").Kind == "file" && at("empty").Modified == 1e18+5,
		"a line in a name":    at("two words\nand lines").Kind == "file",
	} {
		if !is {
			return nil, fmt.Errorf("the client does not see %s in its tree, so the restore would not show it", what)
		}
	}
	return nil, nil
}

var holes = func() string {
	sum := sha256.Sum256(append(make([]byte, 3000), "end"...))
	return hex.EncodeToString(sum[:])
}()

var baseRule = regexp.MustCompile(`^authority[A-Za-z0-9._-]{1,200}$`)

func baseFiles(r *Runner, out []byte) (map[string]string, error) {
	var a admin.TakeoverReply
	if err := json.Unmarshal(out, &a); err != nil {
		return nil, err
	}
	if len(a.Files) != 2 {
		return nil, fmt.Errorf("it names %d files, and not two: %v %+v", len(a.Files), a.Files, a.Refused)
	}
	values := map[string]string{}
	for i, f := range a.Files {
		if path.Dir(f) != r.Site.Nodes[2].Dir+"/control" || !baseRule.MatchString(path.Base(f)) {
			return nil, fails("%q is no file beside the authority", f)
		}
		values["base"+strconv.Itoa(i+1)] = path.Base(f)
	}
	hash, ok := strings.CutPrefix(path.Ext(a.Files[0]), ".successor-")
	if !ok || !hexRule.MatchString(hash) {
		return nil, fails("%q does not name the new authority", a.Files[0])
	}
	values["successor"] = hash
	return values, nil
}

func moved(r *Runner, _ []byte) (map[string]string, error) {
	return map[string]string{"moved": string(r.plan.Exercise), "authority": r.value("successor")}, nil
}

// allowlist writes the one document of a barrier that no command of HomelabFS writes: it comes from the plan of whoever controls the run.
func allowlist(r *Runner, _ []byte) (map[string]string, error) {
	s, v := r.Site, r.Site.Volume
	a := admin.SnapshotAllowlist{Schema: admin.SnapshotAllowlistSchema, Run: s.Run, RunK: strconv.Itoa(s.RunK), PlanSHA256: r.hash, Cluster: s.Cluster, Closure: r.value("closure"), HoldPrefix: s.tag("")}
	for i, n := range s.Nodes {
		for _, role := range roles {
			key := letter(i) + "_" + role
			e := admin.SnapshotAllowlistEntry{Node: n.ID, Host: n.Name, Dataset: s.dataset(n, role), DatasetGUID: r.value("guid_" + key), Role: role, Children: []string{}, EncryptionRoot: r.value("root_" + key), KeyID: "lab"}
			if role != "control" {
				e.Volume = &v
			}
			a.Entries = append(a.Entries, e)
		}
	}
	slices.SortFunc(a.Entries, func(a, b admin.SnapshotAllowlistEntry) int {
		return strings.Compare(a.Node+"\x00"+a.Dataset, b.Node+"\x00"+b.Dataset)
	})
	raw, err := admin.EncodeSnapshotAllowlist(a)
	if err != nil {
		return nil, err
	}
	return nil, os.WriteFile(r.kept("allowlist"), raw, 0o600)
}

func phase(want string) check {
	return func(_ *Runner, out []byte) (map[string]string, error) {
		var st admin.SnapshotBarrierStatus
		if err := json.Unmarshal(out, &st); err != nil {
			return nil, err
		}
		why := ""
		if st.AbortReason != nil {
			why = *st.AbortReason
		}
		if st.Phase == "ABORTED" || st.Phase == "RELEASED" && (st.Outcome == nil || *st.Outcome != "CAPTURED" || want != "RELEASED") {
			return nil, fails("the set is lost: %s %s. Clients write on. See runbook 07, \"When it fails\", then do the next attempt", st.Phase, why)
		}
		if st.Phase != want {
			return nil, fmt.Errorf("the barrier is at %s %s", st.Phase, why)
		}
		return nil, nil
	}
}

func forgotten(_ *Runner, out []byte) (map[string]string, error) {
	var st admin.SnapshotBarrierStatus
	if err := json.Unmarshal(out, &st); err != nil {
		return nil, err
	}
	if st.Pinned || st.ReleasePending {
		return nil, fmt.Errorf("node A still keeps the set: %+v", st)
	}
	return nil, nil
}

// hexOf takes one digest or key out of an answer, under the first part of its name.
func hexOf(name string) check {
	short, _, _ := strings.Cut(name, "_")
	return func(_ *Runner, out []byte) (map[string]string, error) {
		var is map[string]any
		if err := json.Unmarshal(out, &is); err != nil {
			return nil, err
		}
		text, _ := is[name].(string)
		if !hexRule.MatchString(text) {
			return nil, fmt.Errorf("it has no %s", name)
		}
		return map[string]string{short: text}, nil
	}
}

// noCopies removes what has files of the volume in clear. The list of the client and what the nodes said stay.
func noCopies(r *Runner, _ []byte) (map[string]string, error) {
	var errs []error
	for _, name := range []string{"packs-a", "packs-b", "packs-c", "shelf", "files"} {
		if err := os.Remove(r.kept(name)); err != nil && !errors.Is(err, os.ErrNotExist) {
			errs = append(errs, err)
		}
	}
	return nil, errors.Join(errs...)
}
