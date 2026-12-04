package guestbridge

import (
	"encoding/json"
	"maps"
	"slices"
	"strings"
	"testing"

	"git.buetow.org/homelabfs/internal/fsapi"
)

// et4 (docs/design/et4-cleanup-reserves.md, section 8.3) caps a cleanup
// call's QUERY reply at HFS_CLEANUP_BODY_MAX (12,288 bytes) in the guest and
// argues the host never sends more than 9,699 bytes: the result of the four
// cleanup opcodes is closed, the publication is bounded, QUERY carries no
// receipt, and the guest's caps of 4,096 bytes on the context and the claim
// fix the rest. This test pins the host side of that argument.

// cleanupOpcodes are the four opcodes a cleanup unit pays for, with
// arguments of the guest's shape. encodeResult reads only the capability
// tokens and sequence numbers of them (finishLifetime).
func cleanupOpcodes(cap Capability) map[string]map[string]any {
	process := uid(79).String()
	return map[string]map[string]any{
		"FORGET":              {"object": cap, "count": 1},
		"DESCRIPTION_RELEASE": {"description": cap, "release_sequence": ^uint64(0)},
		"DESCRIPTION_CLOSE":   {"description": cap, "process": process, "close_sequence": ^uint64(0)},
		"PROCESS_EXIT":        {"process": process, "exit_sequence": ^uint64(0)},
	}
}

// maxPublication is a valid publication with every field at its longest:
// UUIDs, hashes, the largest serial, epoch and sequence, and kind 13.
func maxPublication(authority string) json.RawMessage {
	id := "ffffffff-ffff-4fff-bfff-ffffffffffff"
	hash := strings.Repeat("f", 64)
	raw, err := marshal(map[string]any{
		"authority_hash": authority, "sequencer_node": id, "sequencer_incarnation": id,
		"serial": ^uint64(0), "selection_hash": hash, "source_manifest_hash": hash,
		"visibility_generation": id,
		"result_ref": map[string]any{
			"cluster": id, "volume": id, "generation": id, "configuration": id,
			"epoch": ^uint64(0), "origin_node": id, "journal_incarnation": id,
			"sequence": ^uint64(0), "frame_hash": hash, "creator_node": id,
			"creator_incarnation": id, "kind": 13,
		},
	})
	if err != nil {
		panic(err)
	}
	return raw
}

// requireClosedResult checks raw is the closed result: exactly the nine
// fields, null attributes and capacity, no capabilities or entries, count
// 0, empty data, code want and a 64-digit id.
func requireClosedResult(t *testing.T, name string, raw json.RawMessage, want string) {
	t.Helper()
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(raw, &fields); err != nil {
		t.Fatalf("%s: %v", name, err)
	}
	keys := slices.Sorted(maps.Keys(fields))
	if strings.Join(keys, ",") != "attributes,capabilities,capacity,code,count,data,entries,id,publication" {
		t.Fatalf("%s: fields %v", name, keys)
	}
	closed := map[string]string{"attributes": "null", "capabilities": "[]", "capacity": "null", "count": "0", "data": `""`, "entries": "[]", "code": `"` + want + `"`}
	for field, value := range closed {
		if string(fields[field]) != value {
			t.Fatalf("%s: %s is %s, want %s", name, field, fields[field], value)
		}
	}
	var id string
	if err := json.Unmarshal(fields["id"], &id); err != nil || len(id) != 64 || !hash(id) {
		t.Fatalf("%s: id %s", name, fields["id"])
	}
}

// TestCleanupResultClosedAndBounded is et4's host pin (8.3): for FORGET,
// DESCRIPTION_RELEASE, DESCRIPTION_CLOSE and PROCESS_EXIT, encodeResult
// gives the closed shape for the success fsservice returns (Result with only
// Position and Generation set) and for every error code; with the largest
// publication and the longest code (TooManyLinks) the result is at most
// 1,265 bytes, and the full TERMINAL QUERY reply on either tuple, with the
// largest cell and the context and the claim at the guest's 4,096-byte caps,
// is at most 9,699 bytes, under HFS_CLEANUP_BODY_MAX.
func TestCleanupResultClosedAndBounded(t *testing.T) {
	f := newRollbackFixture(t)
	f.s.config.Validation = nil // a real publication, as in production
	publication := maxPublication(f.c.AuthorityHash)
	if len(publication) != 1070 {
		t.Fatalf("largest publication is %d bytes, the design's bound is 1,070", len(publication))
	}
	codes := slices.Collect(maps.Keys(errnoNames()))
	longest := 0
	for op, args := range cleanupOpcodes(f.rootCap) {
		for _, code := range codes {
			out := Outcome{Result: fsapi.Result{Code: code, Position: fsapi.Position{Volume: uid(1), Generation: uid(4), Configuration: uid(5), Epoch: 1}, Generation: uid(6)}, Publication: publication}
			raw, err := f.s.result(t.Context(), f.binding(t, op, args), out)
			if err != nil {
				t.Fatalf("%s %v: %v", op, code, err)
			}
			requireClosedResult(t, op, raw, errnoNames()[code])
			longest = max(longest, len(raw))
		}
	}
	if longest != 1265 {
		t.Fatalf("longest cleanup result is %d bytes, the design's bound is 1,265", longest)
	}
	result := json.RawMessage(`{"attributes":null,"capabilities":[],"capacity":null,"code":"TooManyLinks","count":0,"data":"","entries":[],"id":"` + strings.Repeat("f", 64) + `","publication":` + string(publication) + `}`)
	if len(result) != longest {
		t.Fatalf("the longest result's spelling is %d bytes, encodeResult gave %d", len(result), longest)
	}
	// The guest caps the context and the claim at 4,096 bytes each
	// (hfs_reply_scope); stand-in objects of exactly that size take their
	// place in the envelope.
	capped := func() json.RawMessage {
		return json.RawMessage(`{"x":"` + strings.Repeat("a", 4096-8) + `"}`)
	}
	for _, protocol := range []Protocol{MappedProtocol(), TerminalProtocol()} {
		reply, err := marshal(map[string]any{"cell": MaxCell, "context": capped(), "op": "QUERY", "payload": map[string]any{"claim": capped(), "result": result, "status": "TERMINAL"}, "protocol": protocol, "verification": nil})
		if err != nil {
			t.Fatal(err)
		}
		if len(reply) > 9699 || len(reply) > 12288 {
			t.Fatalf("cleanup QUERY reply on %v is %d bytes, over 9,699", protocol, len(reply))
		}
		t.Logf("cleanup QUERY reply on %v: %d bytes (result %d)", protocol, len(reply), len(result))
	}
	if real, err := marshal(f.c); err != nil || len(real) > 4096 {
		t.Fatalf("the fixture's context is %d bytes: %v", len(real), err)
	}
}
