package brokerend

import (
	"crypto/ed25519"
	"crypto/sha256"
	"crypto/x509"
	"encoding/hex"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"strings"

	"git.buetow.org/homelabfs/internal/admin"
	"git.buetow.org/homelabfs/internal/fencebroker"
	"git.buetow.org/homelabfs/internal/fencebroker/codec"
	"git.buetow.org/homelabfs/internal/journal/record"
)

const maxPlans = 1 << 20

// plansFile is the document that -plans names: the approved runs, as the broker is given them. A plan of form 1 has
// plan_sha256, one of form 2 plan_object.
type plansFile struct {
	Plans []planJSON `json:"plans"`
}

type planJSON struct {
	Run        string       `json:"run"`
	Recovery   string       `json:"recovery"`
	Form       uint8        `json:"form"`
	PlanSHA256 string       `json:"plan_sha256,omitempty"`
	PlanObject objectJSON   `json:"plan_object,omitzero"`
	Targets    []targetJSON `json:"targets"`
}

type objectJSON struct {
	Kind   uint16 `json:"kind"`
	Length uint32 `json:"length"`
	SHA256 string `json:"sha256"`
}

type targetJSON struct {
	VM         string     `json:"vm"`
	Collateral []roleJSON `json:"collateral"`
}

type roleJSON struct {
	Kind    string `json:"kind"`
	Subject string `json:"subject"`
}

var roleKinds = map[string]fencebroker.RoleKind{"sequencer": fencebroker.RoleSequencer, "partner": fencebroker.RolePartner,
	"replica": fencebroker.RoleReplica, "etcd": fencebroker.RoleEtcd, "mount": fencebroker.RoleMount, "workload": fencebroker.RoleWorkload}

// DecodePlans reads a plans file strictly. CheckPlans then compares it with the allowlist.
func DecodePlans(raw []byte) ([]fencebroker.Plan, error) {
	var f plansFile
	if _, err := admin.StrictJSONKeys(raw, maxPlans, &f); err != nil {
		return nil, fmt.Errorf("plans: %w", err)
	}
	out := make([]fencebroker.Plan, 0, len(f.Plans))
	for i, p := range f.Plans {
		plan, err := p.plan()
		if err != nil {
			return nil, fmt.Errorf("plans: number %d: %w", i+1, err)
		}
		out = append(out, plan)
	}
	if len(out) == 0 {
		return nil, errors.New("plans: there is none")
	}
	return out, nil
}

// EncodePlan is a plans file with one plan of form 1. sum is its plan_sha256: the digest of the plan without that field, so an approval that names it
// is for these guests with these roles.
func EncodePlan(run, recovery record.UUID, targets []fencebroker.PlanTarget) (raw []byte, sum record.Hash, err error) {
	p := planJSON{Run: run.String(), Recovery: recovery.String(), Form: codec.Form1}
	for _, t := range targets {
		j := targetJSON{VM: t.VM.String()}
		for _, r := range t.Collateral {
			j.Collateral = append(j.Collateral, roleJSON{Kind: KindName(r.Kind), Subject: r.Subject.String()})
		}
		p.Targets = append(p.Targets, j)
	}
	if raw, err = json.Marshal(p); err != nil {
		return nil, sum, err
	}
	sum = sha256.Sum256(raw)
	p.PlanSHA256 = hex.EncodeToString(sum[:])
	if raw, err = json.MarshalIndent(plansFile{Plans: []planJSON{p}}, "", "  "); err != nil {
		return nil, sum, err
	}
	raw = append(raw, '\n')
	_, err = DecodePlans(raw)
	return raw, sum, err
}

// CheckDigest refuses a plan of form 1 whose plan_sha256 is not that of EncodePlan: somebody changed the guests or roles that were approved.
// Not every plans file is from there, so DecodePlans does not ask.
func CheckDigest(p fencebroker.Plan) error {
	if p.Form != codec.Form1 {
		return nil
	}
	if _, sum, err := EncodePlan(p.Run, p.Recovery, p.Targets); err != nil || sum != p.PlanSHA256 {
		return errors.Join(fmt.Errorf("plans: the plan of run %v is not the one of its plan_sha256: it was changed, or not made by hfs-fence plan", p.Run), err)
	}
	return nil
}

// KindName is a kind as a plans file has it.
func KindName(k fencebroker.RoleKind) string {
	for name, is := range roleKinds {
		if is == k {
			return name
		}
	}
	return ""
}

func (p planJSON) plan() (out fencebroker.Plan, err error) {
	run, errRun := uuid(p.Run)
	recovery, errRecovery := uuid(p.Recovery)
	out = fencebroker.Plan{Run: run, Recovery: recovery, Form: p.Form}
	errs := []error{errRun, errRecovery}
	switch {
	case p.Form == codec.Form1 && p.PlanObject == (objectJSON{}):
		out.PlanSHA256, err = digest(p.PlanSHA256)
	case p.Form == codec.Form2 && p.PlanSHA256 == "":
		out.Plan = codec.ObjectRef{Kind: p.PlanObject.Kind, Length: p.PlanObject.Length}
		out.Plan.SHA256, err = digest(p.PlanObject.SHA256)
	default:
		err = errors.New("form 1 has plan_sha256 and form 2 has plan_object")
	}
	errs = append(errs, err)
	for _, t := range p.Targets {
		vm, err := uuid(t.VM)
		target := fencebroker.PlanTarget{VM: vm}
		errs = append(errs, err)
		for _, r := range t.Collateral {
			subject, err := uuid(r.Subject)
			if roleKinds[r.Kind] == 0 {
				err = errors.Join(err, fmt.Errorf("role kind %q", r.Kind))
			}
			errs = append(errs, err)
			target.Collateral = append(target.Collateral, fencebroker.Role{Kind: roleKinds[r.Kind], Subject: subject})
		}
		out.Targets = append(out.Targets, target)
	}
	return out, errors.Join(errs...)
}

func uuid(s string) (u record.UUID, err error) {
	if err := admin.CheckUUID(s); err != nil {
		return u, fmt.Errorf("UUID %q: %w", s, err)
	}
	b, err := hex.DecodeString(strings.ReplaceAll(s, "-", ""))
	copy(u[:], b)
	return u, err
}

func digest(s string) (h record.Hash, err error) {
	b, err := hex.DecodeString(s)
	if err != nil || len(b) != len(h) || hex.EncodeToString(b) != s {
		return h, fmt.Errorf("digest %q", s)
	}
	copy(h[:], b)
	return h, nil
}

// DecodeKey reads the attestation key as the runbook makes it. No error says anything of its bytes.
func DecodeKey(raw []byte) (ed25519.PrivateKey, error) {
	refused := errors.New("the attestation key is no single Ed25519 key in PEM and PKCS #8")
	block, rest := pem.Decode(raw)
	if block == nil || block.Type != "PRIVATE KEY" || len(strings.TrimSpace(string(rest))) != 0 {
		return nil, refused
	}
	key, err := x509.ParsePKCS8PrivateKey(block.Bytes)
	if err != nil {
		return nil, refused
	}
	if k, ok := key.(ed25519.PrivateKey); ok {
		return k, nil
	}
	return nil, refused
}
