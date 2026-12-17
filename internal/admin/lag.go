package admin

import (
	"context"
	"encoding/json"
)

// lagOperation is the opt-in replication lag observation (R21). Without a
// Config.ReplicationLag hook, the default, it is an unrecognized operation
// exactly as before: denied and audited like every other unknown name.
const lagOperation = "replication-lag"

// ReplicationLag is the async delivery observation of one node (R21;
// Replication-protocol.md D6): one entry per (replica lifetime, held stream),
// never a scalar maximum. Converged means every entry is CURRENT and nothing
// is owed; it is the only zero lag. CURRENT and Converged are durable
// checkpoint facts, not liveness: a replica that went away after reaching
// CURRENT stays CURRENT until something new is owed. Disconnected lists only
// sessions that failed or could not be opened in the last uncut pass.
// CutPasses counts passes cut by the pass deadline; LastPassCut marks the
// entries as from an earlier pass. Stopped names the local failure that ended
// the delivery loop, if any. It is local observation, not distributed
// readiness evidence, and grants nothing. One reply holds roughly 35-40
// entries before the 16 KiB admin frame refuses it.
type ReplicationLag struct {
	Enabled      bool       `json:"enabled"`
	Passes       uint64     `json:"passes"`
	CutPasses    uint64     `json:"cut_passes"`
	LastPassCut  bool       `json:"last_pass_cut"`
	Converged    bool       `json:"converged"`
	Stopped      string     `json:"stopped,omitempty"`
	Disconnected []string   `json:"disconnected"`
	Throttled    int        `json:"throttled"`
	Released     int        `json:"released"`
	Entries      []LagEntry `json:"entries"`
}

// LagEntry is one D6 lag vector entry. Identities are canonical UUID text;
// Through is the replica's verified durable checkpoint, Received its RAM
// copy length (a hint only) and State one of UNKNOWN, BEHIND, CURRENT, HOLE,
// CONFLICT, LOST or UNAVAILABLE.
type LagEntry struct {
	ReplicaNode        string   `json:"replica_node"`
	ReplicaIncarnation string   `json:"replica_incarnation"`
	StreamOrigin       string   `json:"stream_origin"`
	StreamJournal      string   `json:"stream_journal"`
	OwedTail           uint64   `json:"owed_tail"`
	Through            uint64   `json:"through"`
	Received           uint64   `json:"received"`
	FirstHole          uint64   `json:"first_hole"`
	FramesBehind       uint64   `json:"frames_behind"`
	BytesBehind        int64    `json:"bytes_behind"`
	State              string   `json:"state"`
	Causes             []string `json:"causes"`
}

// lagResponse answers an authorized lag read. A request with control fields,
// a failing hook and an observation that would not fit one admin frame
// report an error, never a partial vector. The control-field check lives
// here, not in decodeRequest, so that without a hook the name stays an
// unrecognized operation (denied and audited) exactly as before R21.
func (s *Server) lagResponse(ctx context.Context, r Request) Response {
	response := Response{Version: protocolVersion}
	if r.Fault != "" || r.Enabled || r.ExpectedNode != "" || r.ExpectedVolume != "" || r.ExpectedGeneration != "" {
		response.Error = "replication lag has no control fields"
		return response
	}
	lag, err := s.config.ReplicationLag(ctx)
	if err != nil {
		response.Error = "replication lag unavailable"
		return response
	}
	response.ReplicationLag = &lag
	if raw, err := json.Marshal(response); err != nil || len(raw)+1 > maxFrame {
		return Response{Version: protocolVersion, Error: "replication lag exceeds admin bound"}
	}
	return response
}
