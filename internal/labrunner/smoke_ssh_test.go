package labrunner

import (
	"bytes"
	"encoding/json"
	"os"
	"strings"
	"testing"
)

func TestSmokeEndpointsAreInThePlanAndItsHash(t *testing.T) {
	for name, tc := range map[string]struct {
		change func(*Plan)
		want   string
	}{
		"no guest endpoint":  {func(p *Plan) { p.Live.Volumes[0].GuestSSH = SmokeSSH{} }, "not the target's address"},
		"no host endpoint":   {func(p *Plan) { p.Live.Volumes[0].HostSSH = SmokeSSH{} }, "SSH address"},
		"not the target":     {func(p *Plan) { p.Live.Volumes[0].GuestSSH.Address = "192.0.2.99" }, "not the target's address"},
		"a name":             {func(p *Plan) { p.Live.Volumes[0].HostSSH.Address = "f0" }, "SSH address"},
		"an option":          {func(p *Plan) { p.Live.Volumes[0].HostSSH.Address = "-oProxyCommand=x" }, "SSH address"},
		"wildcard":           {func(p *Plan) { p.Live.Volumes[0].HostSSH.Address = "0.0.0.0" }, "SSH address"},
		"multicast":          {func(p *Plan) { p.Live.Volumes[0].HostSSH.Address = "224.0.0.1" }, "SSH address"},
		"broadcast":          {func(p *Plan) { p.Live.Volumes[0].HostSSH.Address = "255.255.255.255" }, "SSH address"},
		"zone":               {func(p *Plan) { p.Live.Volumes[0].HostSSH.Address = "fe80::1%em0" }, "SSH address"},
		"loopback":           {func(p *Plan) { p.Live.Volumes[0].HostSSH.Address = "127.0.0.1" }, "loopback"},
		"port":               {func(p *Plan) { p.Live.Volumes[0].HostSSH.Port = 0 }, "SSH port"},
		"large port":         {func(p *Plan) { p.Live.Volumes[0].HostSSH.Port = 65536 }, "SSH port"},
		"no user":            {func(p *Plan) { p.Live.Volumes[0].HostSSH.User = "" }, "SSH user"},
		"user is an option":  {func(p *Plan) { p.Live.Volumes[0].HostSSH.User = "-v" }, "SSH user"},
		"user with an at":    {func(p *Plan) { p.Live.Volumes[0].HostSSH.User = "a@b" }, "SSH user"},
		"no alias":           {func(p *Plan) { p.Live.Volumes[0].HostSSH.HostKeyAlias = "" }, "alias"},
		"wildcard alias":     {func(p *Plan) { p.Live.Volumes[0].HostSSH.HostKeyAlias = "*" }, "alias"},
		"alias with a space": {func(p *Plan) { p.Live.Volumes[0].HostSSH.HostKeyAlias = "f0 r0" }, "alias"},
		"upper-case alias":   {func(p *Plan) { p.Live.Volumes[0].HostSSH.HostKeyAlias = "F0" }, "alias"},
		"one address":        {func(p *Plan) { p.Live.Volumes[0].HostSSH.Address = "192.0.2.10" }, "the same address"},
		"one alias":          {func(p *Plan) { p.Live.Volumes[0].HostSSH.HostKeyAlias = "r0" }, "the same host key alias"},
	} {
		t.Run(name, func(t *testing.T) {
			p, _, _ := liveFixture(t)
			tc.change(&p)
			if err := p.Validate(); err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("%v, want %q", err, tc.want)
			}
		})
	}
	p := twoVolumes(t)
	p.Live.Volumes[1].NFSPort++
	before, err := p.Hash()
	if err != nil {
		t.Fatal(err)
	}
	p.Live.Volumes[1].HostSSH.User = "another"
	if err := p.Validate(); err == nil || !strings.Contains(err.Error(), "two different SSH endpoints") {
		t.Fatalf("one host with two endpoints: %v", err)
	}
	p.Live.Volumes[0].HostSSH.User = "another"
	if after, err := p.Hash(); err != nil || after == before {
		t.Fatalf("the login user is not in the approved hash: %v", err)
	}
}

func TestReadSmokeRequestHoldsEveryFieldToThePlan(t *testing.T) {
	read := func(change func(*SmokeRequest), tail string) error {
		p, _, _ := liveFixture(t)
		req, err := smokeRequest(p, "L01-0")
		if err != nil {
			t.Fatal(err)
		}
		change(&req)
		raw, err := json.Marshal(req)
		if err != nil {
			t.Fatal(err)
		}
		_, err = ReadSmokeRequest(bytes.NewReader(append(raw, tail...)))
		return err
	}
	if err := read(func(*SmokeRequest) {}, "\n"); err != nil {
		t.Fatal(err)
	}
	for name, change := range map[string]func(*SmokeRequest){
		"protocol":     func(r *SmokeRequest) { r.Protocol = "hfs-live-v1" },
		"hash":         func(r *SmokeRequest) { r.PlanHash = strings.Repeat("0", 64) },
		"changed plan": func(r *SmokeRequest) { r.Plan.Live.Volumes[0].HostSSH.User = "root" },
		"operation":    func(r *SmokeRequest) { r.Operation = "L02" },
		"volume":       func(r *SmokeRequest) { r.Volume = "all" },
		"unknown step": func(r *SmokeRequest) { r.Step.ID = "other" },
		"changed step": func(r *SmokeRequest) { r.Step.TimeoutSeconds++ },
		"root inode":   func(r *SmokeRequest) { r.RootFileID = 7 },
		"artifact": func(r *SmokeRequest) {
			if err := os.WriteFile(r.Plan.Artifacts[0].Path, []byte("other"), 0o600); err != nil {
				t.Fatal(err)
			}
		},
	} {
		if err := read(change, ""); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
	for name, tail := range map[string]string{"second value": "{}", "garbage": "x", "too long": strings.Repeat(" ", 4<<20)} {
		if err := read(func(*SmokeRequest) {}, tail); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
	if _, err := ReadSmokeRequest(strings.NewReader(`{"protocol":"hfs-live-v2","argv":["x"]}`)); err == nil {
		t.Error("an unknown field was accepted")
	}
}

func TestReadArtifactReturnsOnlyPinnedBytes(t *testing.T) {
	p, _, _ := liveFixture(t)
	if raw, err := p.ReadArtifact("probe", 100); err != nil || string(raw) != "fixture-only" {
		t.Fatalf("%q, %v", raw, err)
	}
	if _, err := p.ReadArtifact("probe", 3); err == nil {
		t.Error("over the limit")
	}
	if _, err := p.ReadArtifact("none", 100); err == nil {
		t.Error("unknown artifact")
	}
	for _, a := range p.Artifacts {
		if a.ID == "probe" {
			if err := os.WriteFile(a.Path, []byte("fixture-0nly"), 0o600); err != nil {
				t.Fatal(err)
			}
		}
	}
	if _, err := p.ReadArtifact("probe", 100); err == nil {
		t.Error("changed bytes")
	}
}
