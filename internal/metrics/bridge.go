package metrics

import (
	"bytes"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"slices"
	"strings"
	"syscall"
	"time"

	"git.buetow.org/homelabfs/internal/journal/record"
)

// Reply is one volume socket's answer to the metrics operation as the bridge
// saw it: the decoded exposition, or the error of a failed or late call.
type Reply struct {
	Volume     record.UUID
	Exposition []byte
	Err        error
}

// Fault classifies why the bridge rejected a reply.
type Fault uint8

// Reply faults, in the order the bridge checks them.
const (
	FaultCall         Fault = iota + 1 // the metrics call failed or missed its deadline
	FaultMalformed                     // the exposition does not parse strictly
	FaultBridgeFamily                  // a family of the bridge or of the export supervisor appears in the reply
	FaultHelpType                      // HELP or TYPE differs from the first accepted reply
	FaultVolume                        // a sample lacks the socket's volume label
	FaultNode                          // a sample carries a node label
	FaultNoUp                          // no homelabfs_up sample for the socket's volume
)

// Rejection names a reply that contributed no samples, its fault and a
// human-readable reason.
type Rejection struct {
	Volume record.UUID
	Fault  Fault
	Reason string
}

// BridgeFileName is the node's textfile name, homelabfs-<node>.prom.
func BridgeFileName(node record.UUID) string { return "homelabfs-" + node.String() + ".prom" }

// Merge builds one node's textfile from the volume replies under the bridge
// merge rules of Observability.md: each reply is parsed strictly; a reply is
// rejected when it failed, does not parse, carries a family of the bridge or of
// the export supervisor (supervisor.go), a
// sample without the socket's volume label or with a node label, HELP/TYPE
// text that differs from the first accepted reply's, or no homelabfs_up
// sample (every daemon reply carries one, so an empty reply is rejected). Accepted samples get
// node=<node>, families are written once in catalog order, and the bridge adds
// scrape_success per reply and its last-run timestamp. Replies are processed
// in volume order, so the result does not depend on the order given.
func Merge(node record.UUID, replies []Reply, now time.Time) ([]byte, []Rejection, error) {
	if !node.Valid() {
		return nil, nil, invalid("bridge node UUID")
	}
	sorted := slices.Clone(replies)
	slices.SortFunc(sorted, func(a, b Reply) int { return bytes.Compare(a.Volume[:], b.Volume[:]) })
	for i, r := range sorted {
		if !r.Volume.Valid() || (i > 0 && sorted[i-1].Volume == r.Volume) {
			return nil, nil, invalid("reply volume %s missing or repeated", r.Volume)
		}
	}
	m := merger{node: node.String(), fams: map[string]*Family{}}
	var rejected []Rejection
	for _, r := range sorted {
		ok := true
		if fault, why := m.accept(r); fault != 0 {
			rejected = append(rejected, Rejection{Volume: r.Volume, Fault: fault, Reason: why})
			ok = false
		}
		m.bridgeSample(famScrapeSuccess, boolValue(ok), Label{"volume", r.Volume.String()})
	}
	m.bridgeSample(famBridgeLastRun, float64(now.Unix()))
	text, err := Encode(m.ordered())
	return text, rejected, err
}

type merger struct {
	node string
	fams map[string]*Family
}

// accept merges one reply or returns its fault; a rejected reply changes
// nothing.
func (m *merger) accept(r Reply) (Fault, string) {
	if r.Err != nil {
		return FaultCall, "call failed: " + r.Err.Error()
	}
	fams, err := Parse(r.Exposition)
	if err != nil {
		return FaultMalformed, err.Error()
	}
	if fault, why := m.check(fams, r.Volume.String()); fault != 0 {
		return fault, why
	}
	for _, f := range fams {
		for _, s := range f.Samples {
			m.sample(f, Sample{Labels: append(slices.Clone(s.Labels), Label{"node", m.node}), Value: s.Value})
		}
	}
	return 0, ""
}

// check applies the merge rules to one parsed reply of volume vol.
func (m *merger) check(fams []Family, vol string) (Fault, string) {
	up := false
	for _, f := range fams {
		if i, ok := catalogIndex[f.Name]; ok && catalog[i].bridge {
			return FaultBridgeFamily, "bridge-owned family " + f.Name
		}
		if strings.HasPrefix(f.Name, supervisorPrefix) {
			return FaultBridgeFamily, "the export supervisor's family " + f.Name
		}
		if old, ok := m.fams[f.Name]; ok && (old.Help != f.Help || old.Type != f.Type) {
			return FaultHelpType, "HELP/TYPE of " + f.Name + " differs from an earlier reply"
		}
		for _, s := range f.Samples {
			if v, ok := labelValue(s.Labels, "volume"); !ok || v != vol {
				return FaultVolume, fmt.Sprintf("%s sample without volume=%s", f.Name, vol)
			}
			if _, ok := labelValue(s.Labels, "node"); ok {
				return FaultNode, f.Name + " sample carries a node label"
			}
			up = up || f.Name == famUp
		}
	}
	if !up {
		return FaultNoUp, "no " + famUp + " sample for volume " + vol
	}
	return 0, ""
}

func (m *merger) sample(f Family, s Sample) {
	dst := m.fams[f.Name]
	if dst == nil {
		dst = &Family{Name: f.Name, Help: f.Help, Type: f.Type}
		m.fams[f.Name] = dst
	}
	dst.Samples = append(dst.Samples, s)
}

func (m *merger) bridgeSample(name string, v float64, labels ...Label) {
	s := catalog[catalogIndex[name]]
	m.sample(Family{Name: s.name, Help: s.help, Type: s.typ}, Sample{Labels: append(labels, Label{"node", m.node}), Value: v})
}

// ordered lists catalog families first, in catalog order, then any family a
// newer daemon added, by name.
func (m *merger) ordered() []Family {
	var out []Family
	for _, s := range catalog {
		if f, ok := m.fams[s.name]; ok {
			out = append(out, *f)
		}
	}
	var extra []string
	for name := range m.fams {
		if _, ok := catalogIndex[name]; !ok {
			extra = append(extra, name)
		}
	}
	slices.Sort(extra)
	for _, name := range extra {
		out = append(out, *m.fams[name])
	}
	return out
}

// AdminReply is the JSON reply of the admin metrics operation.
type AdminReply struct {
	Version    int     `json:"version"`
	Exposition *string `json:"exposition"`
}

// EncodeAdminReply wraps an exposition in the metrics reply envelope and
// fails when the envelope exceeds MaxReplyBytes.
func EncodeAdminReply(exposition []byte) ([]byte, error) {
	return encodeAdminReply(exposition, MaxReplyBytes)
}

func encodeAdminReply(exposition []byte, limit int) ([]byte, error) {
	text := string(exposition)
	raw, err := json.Marshal(AdminReply{Version: 1, Exposition: &text})
	if err != nil {
		return nil, err
	}
	if len(raw) > limit {
		return nil, invalid("reply of %d bytes exceeds %d", len(raw), limit)
	}
	return raw, nil
}

// DecodeAdminReply strictly decodes one metrics reply: at most
// MaxReplyBytes, version 1, exactly the two fields, no trailing data.
func DecodeAdminReply(raw []byte) (string, error) {
	if len(raw) > MaxReplyBytes {
		return "", invalid("reply of %d bytes exceeds %d", len(raw), MaxReplyBytes)
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	var r AdminReply
	if err := dec.Decode(&r); err != nil {
		return "", invalid("reply: %v", err)
	}
	if _, err := dec.Token(); err != io.EOF {
		return "", invalid("reply has trailing data")
	}
	if r.Version != 1 || r.Exposition == nil {
		return "", invalid("reply version %d or missing exposition", r.Version)
	}
	return *r.Exposition, nil
}

// WriteTextfile atomically replaces DIR/homelabfs-<node>.prom: it writes a
// temporary file in dir, fsyncs it, renames it over the target and fsyncs
// dir, so node_exporter never reads a partial file. It refuses a directory in
// which another user could replace the files (checkTextfileDir). Every step
// uses the directory that was checked, whatever its path names later, and
// the mode is set on the open file, never by name: the bridge often runs as
// root, and a name can be swapped for a symlink to a private file.
func WriteTextfile(dir string, node record.UUID, body []byte) error {
	return WriteTextfileAs(dir, BridgeFileName(node), body)
}

// WriteTextfileAs is WriteTextfile for another file name in dir.
func WriteTextfileAs(dir, file string, body []byte) (err error) {
	root, err := os.OpenRoot(dir)
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, root.Close()) }()
	d, err := root.Open(".")
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, d.Close()) }()
	if err := checkTextfileDir(d); err != nil {
		return err
	}
	name := ".homelabfs-" + rand.Text() + ".tmp"
	tmp, err := root.OpenFile(name, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return err
	}
	// After a successful rename the temporary name no longer exists, so the
	// cleanup's ENOENT is expected and deliberately ignored.
	defer func() { _ = root.Remove(name) }()
	_, werr := tmp.Write(body)
	if werr == nil {
		werr = tmp.Chmod(0o644)
	}
	if werr == nil {
		werr = tmp.Sync()
	}
	if werr = errors.Join(werr, tmp.Close()); werr != nil {
		return werr
	}
	if err := root.Rename(name, file); err != nil {
		return err
	}
	return d.Sync()
}

// checkTextfileDir refuses the open directory d when group or others can
// write it, sticky or not, or when neither the caller nor root owns it.
func checkTextfileDir(d *os.File) error {
	st, err := d.Stat()
	if err != nil {
		return err
	}
	sys, ok := st.Sys().(*syscall.Stat_t)
	if !ok || st.Mode().Perm()&0o022 != 0 || sys.Uid != 0 && int64(sys.Uid) != int64(os.Geteuid()) {
		return fmt.Errorf("metrics: the textfile directory must belong to the caller or root and be writable by its owner only: %s", d.Name())
	}
	return nil
}
