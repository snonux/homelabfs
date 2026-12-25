package brokerend

import (
	"crypto/ed25519"
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"encoding/pem"
	"errors"
	"go/parser"
	"go/token"
	"os"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/fencebroker"
	"git.buetow.org/homelabfs/internal/fencebroker/codec"
	"git.buetow.org/homelabfs/internal/journal/record"
)

// The runs over real stores are in internal/fencebroker (end_test.go), beside the broker that makes them.

// The package can start no program and open no connection, and it does not know the executor of the lab.
func TestThereIsNoWayToAGuest(t *testing.T) {
	t.Parallel()
	files, err := os.ReadDir(".")
	if err != nil {
		t.Fatal(err)
	}
	read := 0
	for _, f := range files {
		if !strings.HasSuffix(f.Name(), ".go") || strings.HasSuffix(f.Name(), "_test.go") {
			continue
		}
		read++
		file, err := parser.ParseFile(token.NewFileSet(), f.Name(), nil, parser.ImportsOnly)
		if err != nil {
			t.Fatal(err)
		}
		for _, i := range file.Imports {
			name, err := strconv.Unquote(i.Path.Value)
			if err != nil || name == "os" || name == "syscall" || strings.HasPrefix(name, "os/") || strings.HasPrefix(name, "net") ||
				strings.HasSuffix(name, "/sshexec") || strings.HasSuffix(name, "/collateral") {
				t.Errorf("%s imports %s", f.Name(), i.Path.Value)
			}
		}
	}
	if read < 4 {
		t.Errorf("%d files read", read)
	}
	n := &none{}
	_, observed := n.Observe(t.Context(), fencebroker.Call{})
	_, roles := n.Roles(t.Context(), codec.Allowlist{}, codec.EnrolledTarget{}, codec.Request{})
	_, _, present := n.Present(t.Context(), codec.Allowlist{}, codec.EnrolledTarget{}, record.UUID{})
	_, authorized := n.Authorize(t.Context(), codec.Request{})
	for _, err := range []error{n.Stop(t.Context(), fencebroker.Call{}), observed, roles, present, authorized} {
		if !errors.Is(err, ErrRefused) {
			t.Error(err)
		}
	}
	if n.asked != 5 {
		t.Errorf("%d calls counted", n.asked)
	}
}

const (
	runID    = "42000000-0000-4000-8000-000000000070"
	recovery = "42000000-0000-4000-8000-000000000071"
	guest    = "42000000-0000-4000-8000-000000000010"
)

var sum = strings.Repeat("99", 32)

func TestDecodePlans(t *testing.T) {
	t.Parallel()
	targets := `"targets":[{"vm":"` + guest + `","collateral":[{"kind":"sequencer","subject":"` + runID + `"},{"kind":"mount","subject":"` + recovery + `"}]}]`
	head := `{"plans":[{"run":"` + runID + `","recovery":"` + recovery + `",`
	form1 := head + `"form":1,"plan_sha256":"` + sum + `",` + targets + `}]}`
	form2 := head + `"form":2,"plan_object":{"kind":2,"length":7,"sha256":"` + sum + `"},` + targets + `}]}`
	id := func(b byte) record.UUID { return record.UUID{0: 0x42, 6: 0x40, 8: 0x80, 15: b} }
	digest := record.Hash(slices.Repeat([]byte{0x99}, 32))
	want := []fencebroker.PlanTarget{{VM: id(0x10), Collateral: []fencebroker.Role{{Kind: fencebroker.RoleSequencer, Subject: id(0x70)}, {Kind: fencebroker.RoleMount, Subject: id(0x71)}}}}
	for raw, pin := range map[string]fencebroker.Plan{form1: {Form: 1, PlanSHA256: digest}, form2: {Form: 2, Plan: codec.ObjectRef{Kind: 2, Length: 7, SHA256: digest}}} {
		plans, err := DecodePlans([]byte(raw))
		if err != nil || len(plans) != 1 {
			t.Fatalf("%s: %v", raw, err)
		}
		p := plans[0]
		if p.Run != id(0x70) || p.Recovery != id(0x71) || p.Form != pin.Form || p.PlanSHA256 != pin.PlanSHA256 || p.Plan != pin.Plan ||
			len(p.Targets) != 1 || p.Targets[0].VM != want[0].VM || !slices.Equal(p.Targets[0].Collateral, want[0].Collateral) {
			t.Errorf("%+v", p)
		}
		for name, bad := range map[string]string{
			"nothing": "", "no plan": `{"plans":[]}`, "unknown field": strings.Replace(raw, `"form"`, `"x":1,"form"`, 1),
			"twice the same field": strings.Replace(raw, `"form"`, `"run":"`+runID+`","form"`, 1), "trailing": raw + "{}",
			"form 3":        strings.Replace(raw, `"form":`+strconv.Itoa(int(pin.Form)), `"form":3`, 1),
			"other form":    strings.Replace(raw, `"form":`+strconv.Itoa(int(pin.Form)), `"form":`+strconv.Itoa(int(3-pin.Form)), 1),
			"short digest":  strings.Replace(raw, sum, sum[2:], 1),
			"upper case":    strings.Replace(raw, sum, strings.Repeat("AB", 32), 1),
			"bad run":       strings.Replace(raw, runID, "x", 1),
			"bad recovery":  strings.Replace(raw, recovery, "x", 1),
			"bad guest":     strings.Replace(raw, guest, "x", 1),
			"unknown role":  strings.Replace(raw, "mount", "root", 1),
			"bad subject":   strings.Replace(raw, `"mount","subject":"`+recovery, `"mount","subject":"x`, 1),
			"a null inside": strings.Replace(raw, `"mount"`, `null`, 1),
		} {
			if bad == raw {
				t.Fatalf("%s: not changed", name)
			}
			if got, err := DecodePlans([]byte(bad)); err == nil {
				t.Errorf("%s: %+v", name, got)
			}
		}
	}
}

// The key is what the runbook's openssl genpkey writes, and no error shows a byte of it.
func TestDecodeKey(t *testing.T) {
	t.Parallel()
	_, key, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	der, err := x509.MarshalPKCS8PrivateKey(key)
	if err != nil {
		t.Fatal(err)
	}
	good := pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: der})
	if got, err := DecodeKey(good); err != nil || !got.Equal(key) {
		t.Error("the key is not read:", err)
	}
	other, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	otherDER, err := x509.MarshalPKCS8PrivateKey(other)
	if err != nil {
		t.Fatal(err)
	}
	for name, raw := range map[string][]byte{"nothing": nil, "no PEM": der, "two": slices.Concat(good, good), "cut": pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: der[:20]}),
		"another type": pem.EncodeToMemory(&pem.Block{Type: "PUBLIC KEY", Bytes: der}), "RSA": pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: otherDER})} {
		if got, err := DecodeKey(raw); err == nil || got != nil || err.Error() != "the attestation key is no single Ed25519 key in PEM and PKCS #8" {
			t.Errorf("%s: %v", name, err)
		}
	}
}

func TestKernelsWord(t *testing.T) {
	t.Parallel()
	for state, ok := range map[int]bool{-1: false, 0: true, 1: true, 4: true, 5: false, 6: false} {
		if err := stateError(state, 131*time.Millisecond, nil); (err == nil) != ok {
			t.Errorf("state %d: %v", state, err)
		}
	}
	// The kernel still says 0 after its source is gone; only the error grows.
	for maxError, ok := range map[time.Duration]bool{0: true, maxClockError: true, maxClockError + time.Microsecond: false, 16 * time.Second: false, -1: false} {
		if err := stateError(0, maxError, nil); (err == nil) != ok || err != nil && !strings.Contains(err.Error(), maxError.String()) {
			t.Errorf("maximum error %v: %v", maxError, err)
		}
	}
	failed := errors.New("no such call")
	if err := stateError(0, 0, failed); !errors.Is(err, failed) {
		t.Error(err)
	}
	if state, maxError, err := clockState(); err != nil || state < 0 || state > timeError || maxError <= 0 {
		t.Errorf("this kernel: %d, %v, %v", state, maxError, err)
	}
}
