package labrunner

import (
	"encoding/json"
	"maps"
	"slices"
	"testing"
)

// planWith is the fixture's plan as JSON, with change applied to its first volume.
func planWith(t *testing.T, change func(volume map[string]any)) (Plan, error) {
	t.Helper()
	p, _, _ := liveFixture(t)
	raw, err := json.Marshal(p)
	if err != nil {
		t.Fatal(err)
	}
	var tree map[string]any
	if err := json.Unmarshal(raw, &tree); err != nil {
		t.Fatal(err)
	}
	change(tree["live"].(map[string]any)["volumes"].([]any)[0].(map[string]any))
	if raw, err = json.Marshal(tree); err != nil {
		t.Fatal(err)
	}
	var changed Plan
	if err := json.Unmarshal(raw, &changed); err != nil {
		t.Fatal(err)
	}
	_, err = changed.Hash()
	return changed, err
}

// A plan written before slice A1 has no hash, so no approval can match it.
func TestPlanWithoutEndpointsHasNoHash(t *testing.T) {
	if _, err := planWith(t, func(map[string]any) {}); err != nil {
		t.Fatal(err)
	}
	endpoints := []string{"guest_ssh", "host_ssh"}
	fields := []string{"address", "port", "user", "host_key_alias"}
	for _, e := range endpoints {
		if _, err := planWith(t, func(v map[string]any) { delete(v, e) }); err == nil {
			t.Errorf("a plan without %s has a hash", e)
		}
		for _, f := range fields {
			if _, err := planWith(t, func(v map[string]any) { delete(v[e].(map[string]any), f) }); err == nil {
				t.Errorf("a plan without %s.%s has a hash", e, f)
			}
		}
	}
	if _, err := planWith(t, func(v map[string]any) { delete(v, "guest_ssh"); delete(v, "host_ssh") }); err == nil {
		t.Error("an old plan has a hash")
	}
}

// Every one of the eight values changes the approved hash.
func TestEveryEndpointValueIsInTheHash(t *testing.T) {
	p, _, _ := liveFixture(t)
	hashes := map[string]string{mustHash(p): "unchanged"}
	for name, change := range map[string]func(*Plan){
		"guest address": func(p *Plan) { p.Live.Volumes[0].GuestSSH.Address, p.Targets[0].Address = "192.0.2.12", "192.0.2.12" },
		"guest port":    func(p *Plan) { p.Live.Volumes[0].GuestSSH.Port++ },
		"guest user":    func(p *Plan) { p.Live.Volumes[0].GuestSSH.User += "x" },
		"guest alias":   func(p *Plan) { p.Live.Volumes[0].GuestSSH.HostKeyAlias += "x" },
		"host address":  func(p *Plan) { p.Live.Volumes[0].HostSSH.Address = "192.0.2.22" },
		"host port":     func(p *Plan) { p.Live.Volumes[0].HostSSH.Port++ },
		"host user":     func(p *Plan) { p.Live.Volumes[0].HostSSH.User += "x" },
		"host alias":    func(p *Plan) { p.Live.Volumes[0].HostSSH.HostKeyAlias += "x" },
	} {
		q := p
		live := *p.Live
		live.Volumes, q.Targets, q.Live = slices.Clone(p.Live.Volumes), slices.Clone(p.Targets), &live
		change(&q)
		h, err := q.Hash()
		if err != nil {
			t.Errorf("%s: %v", name, err)
		}
		if other, same := hashes[h]; same {
			t.Errorf("%s: the same hash as %s", name, other)
		}
		hashes[h] = name
	}
	if len(hashes) != 9 {
		t.Errorf("%d hashes: %v", len(hashes), slices.Collect(maps.Values(hashes)))
	}
}

func TestEndpointTextThatSSHCouldReadOtherwise(t *testing.T) {
	good := SmokeSSH{Address: "192.0.2.20", Port: 22, User: "operator", HostKeyAlias: "f0"}
	for _, bad := range []string{"", "root\n", "\nroot", "root ", "ro\x00ot", "-oProxyCommand=x", "%h", "${HOME}", "$(id)", "`id`", "a;b", "a|b", "a'b", `a"b`, `a\b`, "a/b", "~", "root@host", "rööt", "a,b", "!a", "a*", "a?", "[a]", "#a", "|1|a", "@a", "Root", "\u212a"} {
		for name, e := range map[string]SmokeSSH{
			"user":    {good.Address, good.Port, bad, good.HostKeyAlias},
			"alias":   {good.Address, good.Port, good.User, bad},
			"address": {bad, good.Port, good.User, good.HostKeyAlias},
			"tail":    {good.Address + bad + "x", good.Port, good.User, good.HostKeyAlias},
		} {
			if e.Check() == nil {
				t.Errorf("%s %q accepted", name, bad)
			}
		}
	}
	for _, address := range []string{"192.0.2.020", "3221225994", "0xc0000214", "192.0.2", "[2001:db8::1]", "2001:DB8::1", "::ffff:192.0.2.1", "::", "ff02::1", "ssh://192.0.2.1", "u@192.0.2.1"} {
		e := good
		e.Address = address
		if e.Check() == nil {
			t.Errorf("address %q accepted", address)
		}
	}
}
