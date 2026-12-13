package admin

import (
	"bytes"
	"context"
	"os"
	"strings"
	"testing"
)

const tRealm = "5eed5eed-0000-4000-8000-000000000001"

func tPolicy() Policy {
	return Policy{Schema: PolicySchema, DaemonUID: 1001, Realm: tRealm,
		Read: []uint32{1001, 2000}, Control: []uint32{1001}, Recovery: []uint32{2000}}
}

func TestPolicyCanonicalRoundTrip(t *testing.T) {
	b, err := EncodePolicy(tPolicy())
	if err != nil {
		t.Fatal(err)
	}
	want := `{"control":[1001],"daemon_uid":1001,"read":[1001,2000],"realm":"` + tRealm + `","recovery":[2000],"schema":"homelabfs.admin-policy/1"}`
	if string(b) != want {
		t.Fatalf("policy bytes\n got %s\nwant %s", b, want)
	}
	back, err := DecodePolicy(b)
	if err != nil {
		t.Fatal(err)
	}
	if again, err := EncodePolicy(back); err != nil || !bytes.Equal(again, b) {
		t.Fatalf("policy roundtrip changed: %v", err)
	}
	for name, bad := range strictNegatives(b, `"daemon_uid":1001`, `"control":[1001]`) {
		if _, err := DecodePolicy(bad); err == nil {
			t.Fatalf("%s policy accepted: %s", name, bad)
		}
	}
}

func TestPolicyValidation(t *testing.T) {
	for _, test := range []struct {
		name   string
		mutate func(*Policy)
	}{
		{"schema", func(p *Policy) { p.Schema = "homelabfs.admin-policy/2" }},
		{"zero realm", func(p *Policy) { p.Realm = "00000000-0000-0000-0000-000000000000" }},
		{"unsorted read", func(p *Policy) { p.Read = []uint32{2000, 1001} }},
		{"duplicate read", func(p *Policy) { p.Read = []uint32{1001, 1001, 2000} }},
		{"control for another uid", func(p *Policy) { p.Control = []uint32{2000} }},
		{"daemon holds recovery", func(p *Policy) { p.Recovery = []uint32{1001}; p.Read = []uint32{1001} }},
		{"recovery without status", func(p *Policy) { p.Read = []uint32{1001} }},
		{"too many principals", func(p *Policy) {
			p.Read = nil
			for i := range MaxPolicyPrincipals + 1 {
				p.Read = append(p.Read, uint32(3000+i))
			}
			p.Recovery = nil
		}},
	} {
		t.Run(test.name, func(t *testing.T) {
			p := tPolicy()
			test.mutate(&p)
			if _, err := EncodePolicy(p); err == nil {
				t.Fatal("invalid policy encoded")
			}
			for _, uid := range []uint32{0, 1001, 2000} {
				for _, l := range []Level{Read, Control, Recovery} {
					if p.Allows(Peer{UID: uid}, l) {
						t.Fatalf("invalid policy admitted uid %d at level %d", uid, l)
					}
				}
			}
		})
	}
}

// The policy admits exactly its listed principals per level: no implicit
// root, no implicit daemon UID, no GID match and no level inheritance.
func TestPolicyNeverWidensBeyondListedPrincipals(t *testing.T) {
	p := tPolicy()
	cases := []struct {
		peer  Peer
		level Level
		want  bool
	}{
		{Peer{UID: 1001}, Read, true},
		{Peer{UID: 1001}, Control, true},
		{Peer{UID: 1001}, Recovery, false},
		{Peer{UID: 2000}, Read, true},
		{Peer{UID: 2000}, Control, false},
		{Peer{UID: 2000}, Recovery, true},
		{Peer{UID: 0}, Read, false},
		{Peer{UID: 0}, Recovery, false},
		{Peer{UID: 3000, GID: 2000}, Recovery, false},
		{Peer{UID: 3000, GID: 1001}, Read, false},
		{Peer{UID: 2000}, Level(0), false},
		{Peer{UID: 2000}, Level(4), false},
	}
	for _, c := range cases {
		if got := p.Allows(c.peer, c.level); got != c.want {
			t.Fatalf("Allows(%+v, %d) = %v, want %v", c.peer, c.level, got, c.want)
		}
	}
	if (Policy{}).Allows(Peer{UID: 0}, Read) {
		t.Fatal("zero policy admitted a principal")
	}
	empty := Policy{Schema: PolicySchema, DaemonUID: 1001, Realm: tRealm}
	for _, l := range []Level{Read, Control, Recovery} {
		if empty.Allows(Peer{UID: 1001}, l) {
			t.Fatal("empty policy admitted the daemon uid implicitly")
		}
	}
}

// The policy is a restriction hook for Config.Authorize: even when it lists
// a recovery administrator, the admin1.0 server denies every emergency
// operation and audits one denied event.
func TestPolicyAuthorizeKeepsRecoveryDispatchDisabled(t *testing.T) {
	euid := uint32(os.Geteuid())
	p := Policy{Schema: PolicySchema, DaemonUID: euid + 1, Realm: tRealm,
		Read: []uint32{euid}, Recovery: []uint32{euid}}
	if euid == 0 {
		p.DaemonUID = 1
	}
	if !p.Allows(Peer{UID: euid}, Recovery) {
		t.Fatal("fixture policy does not list the test uid for recovery")
	}
	for _, op := range []string{"emergency-approve", "emergency-apply", "emergency-resume"} {
		c := testConfig(t)
		events := []Event{}
		c.Authorize = p.Authorize()
		c.Audit = func(_ context.Context, e Event) error { events = append(events, e); return nil }
		s := testServer(t, c)
		response := s.dispatch(t.Context(), Peer{UID: euid}, Request{Version: 1, Operation: op})
		if response.Error == "" || len(events) != 1 || events[0].Outcome != "denied" {
			t.Fatalf("%s escaped the disabled recovery dispatch: %+v %+v", op, response, events)
		}
	}
}

// strictNegatives derives the strict-JSON negatives of canonical bytes:
// duplicate, unknown, null, trailing data and whitespace.
func strictNegatives(b []byte, pair, arrayPair string) map[string][]byte {
	key := func(p string) string { return p[:strings.Index(p, ":")] }
	clone := func(extra string) []byte { return append(bytes.Clone(b), extra...) }
	return map[string][]byte{
		"duplicate":      bytes.Replace(b, []byte("{"), []byte("{"+pair+","), 1),
		"duplicate last": bytes.Replace(b, []byte("}"), []byte(","+pair+"}"), 1),
		"unknown":        bytes.Replace(b, []byte("{"), []byte(`{"zz_unknown":1,`), 1),
		"null":           bytes.Replace(b, []byte(pair), []byte(key(pair)+":null"), 1),
		"null array":     bytes.Replace(b, []byte(arrayPair), []byte(key(arrayPair)+":null"), 1),
		"trailing":       clone(" {}"),
		"trailing space": clone(" "),
		"whitespace":     bytes.Replace(b, []byte(":"), []byte(": "), 1),
	}
}

// StrictJSONKeys itself refuses duplicates and nulls at any depth, so a
// caller that skips the canonical re-encode is still strict.
func TestStrictJSONKeysRefusesDuplicatesAndNullsAtDepth(t *testing.T) {
	var v map[string]any
	keys, err := StrictJSONKeys([]byte(`{"b":[{"x":1}],"a":{"y":2}}`), 1<<10, &v)
	if err != nil || strings.Join(keys, ",") != "a,b" {
		t.Fatalf("valid document: %v %v", keys, err)
	}
	for _, raw := range []string{
		`{"a":1,"a":2}`,
		`{"a":{"y":1,"y":2}}`,
		`{"a":[{"y":1,"y":2}]}`,
		`{"a":null}`,
		`{"a":{"y":null}}`,
		`{"a":[1,null]}`,
		`null`,
		`{"a":1} {}`,
		`{"a":1}x`,
	} {
		var out map[string]any
		if _, err := StrictJSONKeys([]byte(raw), 1<<10, &out); err == nil {
			t.Fatalf("accepted %s", raw)
		}
	}
	if _, err := StrictJSONKeys([]byte(`{"a":1}`), 3, &v); err == nil {
		t.Fatal("oversized document accepted")
	}
	if _, err := StrictJSONKeys([]byte("{\"a\":\"\xff\"}"), 1<<10, &v); err == nil {
		t.Fatal("invalid UTF-8 accepted")
	}
}
