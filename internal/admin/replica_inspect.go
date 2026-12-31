package admin

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"strings"
	"time"
	"unicode/utf8"
)

// Serving replica-inspect (tasks cw3 and hb5; docs/design/Lab-mount.md, "Inspect
// a replica"). Off by default: only a server whose Config.InspectReplica is set dispatches
// it. It is a Read-level observation like replication-lag, so it is not audited. It has a
// volume and a slot, so older servers refuse it as an invalid request.

// OpReplicaInspect asks this node for the digest of its own replica at one slot.
const OpReplicaInspect = "replica-inspect"

// inspectTimeout replaces ioTimeout for the hook, which reads the whole volume and its
// history from the disk. The larger lab volume has 512 KiB and 255 changes, which took 3 to 5 s,
// so this is far more than it needs, and still bounds a disk that hangs.
const inspectTimeout = inspectSlowdown * 30 * time.Second

// maxInspectError bounds the text of a failure. In JSON a byte can take six.
const maxInspectError = 2 << 10

var errInspectBusy = errors.New("busy: another replica inspection runs on this node; ask again")

// ReplicaInspectRequest needs every field.
type ReplicaInspectRequest struct {
	Version   int    `json:"version"`
	Operation string `json:"operation"`
	Volume    string `json:"volume"`
	Slot      uint64 `json:"slot"`
}

// ReplicaInspection is what one node says of its own replica. Digest is that of the volume at
// exactly Slot (docs/Live-smoke-tests.md, "The digest of the replicas"). Received, Durable and
// Applied are slots too, never journal positions, so they compare with a checkpoint; each says
// "at least this slot". Certificate and the Journal positions are frames of A's journal, for a
// person who looks for a difference, and so are Objects and Bytes.
type ReplicaInspection struct {
	Node            string            `json:"node"`
	Volume          string            `json:"volume"`
	Slot            uint64            `json:"slot"`
	Certificate     CertificateOfSlot `json:"certificate"`
	Received        uint64            `json:"received"`
	Durable         uint64            `json:"durable"`
	Applied         uint64            `json:"applied"`
	JournalReceived uint64            `json:"journal_received"`
	JournalDurable  uint64            `json:"journal_durable"`
	Digest          string            `json:"digest"`
	Objects         int               `json:"objects"`
	Bytes           uint64            `json:"bytes"`
	// Checkpoint is the one that the node's view began from. It is absent if that began with the
	// empty volume, and then the answer is what it was before this field.
	Checkpoint CheckpointOfView `json:"checkpoint,omitzero"`
	// Base is the digest of what an authority began with that a takeover made, its ledger included.
	// It is absent under the first authority.
	Base string `json:"base,omitempty"`
}

// CheckpointOfView names a checkpoint by its digest and by the last slot that it covers.
type CheckpointOfView struct {
	SHA256 string `json:"sha256"`
	Slot   uint64 `json:"slot"`
}

// CertificateOfSlot names the frame with which A selected the slot.
type CertificateOfSlot struct {
	StreamOrigin  string `json:"stream_origin"`
	StreamJournal string `json:"stream_journal"`
	Sequence      uint64 `json:"sequence"`
	SHA256        string `json:"sha256"`
}

// answers says why i is no answer to r, or nil. Both ends ask it.
func (i ReplicaInspection) answers(r ReplicaInspectRequest) error {
	switch {
	case i.Volume != r.Volume || i.Slot != r.Slot:
		return fmt.Errorf("the replica inspection is of slot %d of volume %s, not of slot %d of %s", i.Slot, i.Volume, r.Slot, r.Volume)
	case i.Node == "" || checkHash(i.Digest) != nil || checkHash(i.Certificate.SHA256) != nil:
		return errors.New("the replica inspection has no node, digest or certificate")
	case min(i.Received, i.Durable, i.Applied) < i.Slot || min(i.JournalReceived, i.JournalDurable) < i.Certificate.Sequence:
		return errors.New("the replica inspection has a position before its slot")
	case i.Checkpoint != (CheckpointOfView{}) && (checkHash(i.Checkpoint.SHA256) != nil || i.Checkpoint.Slot == 0 || i.Checkpoint.Slot > i.Slot):
		return errors.New("the replica inspection begins with a checkpoint that is none, or behind its slot")
	case i.Base != "" && checkHash(i.Base) != nil:
		return errors.New("the replica inspection has a base that is no digest")
	}
	return nil
}

func decodeReplicaInspect(raw []byte) (ReplicaInspectRequest, error) {
	var r ReplicaInspectRequest
	keys, err := StrictJSONKeys(raw, maxFrame, &r)
	if err != nil {
		return r, err
	}
	if strings.Join(keys, " ") != "operation slot version volume" || r.Version != protocolVersion || r.Operation != OpReplicaInspect || r.Slot == 0 {
		return r, errors.New("admin: replica-inspect needs exactly version, operation, volume and a slot above 0")
	}
	return r, checkUUID(r.Volume)
}

// serveInspect answers raw if it names the operation and the hook is set.
func (s *Server) serveInspect(c *net.UnixConn, peer Peer, raw []byte) (Response, bool) {
	var head struct {
		Operation string `json:"operation"`
	}
	if s.config.InspectReplica == nil || json.Unmarshal(raw, &head) != nil || head.Operation != OpReplicaInspect {
		return Response{}, false
	}
	response := Response{Version: protocolVersion}
	r, err := decodeReplicaInspect(raw)
	switch {
	case err != nil:
		response.Error = "invalid request"
		return response, true
	case !s.authorized(peer, Read):
		response.Error = "permission denied"
		return response, true
	case !s.inspecting.TryLock():
		response.Error = errInspectBusy.Error()
		return response, true
	}
	defer s.inspecting.Unlock()
	if err := c.SetDeadline(time.Now().Add(inspectTimeout + ioTimeout)); err != nil {
		response.Error = "replica inspection: no time limit on the connection"
		return response, true
	}
	ctx, cancel := context.WithTimeout(s.inspectCtx, inspectTimeout)
	defer cancel()
	got, err := s.config.InspectReplica(ctx, r.Volume, r.Slot)
	if err == nil {
		err = got.answers(r)
	}
	if err != nil {
		response.Error = clip("replica inspection: "+err.Error(), maxInspectError)
		return response, true
	}
	response.ReplicaInspection = &got
	return response, true
}

// clip cuts text to at most n bytes of whole characters.
func clip(text string, n int) string {
	text = strings.ToValidUTF8(text, "?")
	if len(text) <= n {
		return text
	}
	for n > 0 && !utf8.RuneStart(text[n]) {
		n--
	}
	return text[:n]
}

// CallReplicaInspect sends the request to the private socket after the same server checks as
// Call. With an error the answer is empty.
func CallReplicaInspect(ctx context.Context, path string, r ReplicaInspectRequest) (ReplicaInspection, error) {
	r.Version, r.Operation = protocolVersion, OpReplicaInspect
	if raw, err := json.Marshal(r); err != nil {
		return ReplicaInspection{}, err
	} else if _, err := decodeReplicaInspect(raw); err != nil {
		return ReplicaInspection{}, err
	}
	response, err := exchangeWithin(ctx, path, r, 0, inspectTimeout+2*ioTimeout)
	if err != nil {
		return ReplicaInspection{}, err
	}
	if response.ReplicaInspection == nil {
		return ReplicaInspection{}, errors.New("admin answer about the replica missing")
	}
	if err := response.ReplicaInspection.answers(r); err != nil {
		return ReplicaInspection{}, err
	}
	return *response.ReplicaInspection, nil
}
