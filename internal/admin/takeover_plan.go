package admin

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"slices"
	"sync"
	"time"
)

// takeover-plan (task ad5, T3; docs/spec/Takeover/15-the-status-of-a-takeover.md, "The plan
// of a takeover"): what a takeover would find at this node now. Without Config.TakeoverPlan,
// the default, it is a request like any unknown one. It is a Read-level operation: it changes
// nothing, not even the audit log, and it opens and promises nothing.

// OpTakeoverPlan asks for the plan.
const OpTakeoverPlan = "takeover-plan"

// The verdicts of a TakeoverPlan. There is no third one that says that a takeover would do:
// what is not known is listed in every plan.
const (
	PlanBlocked = "BLOCKED"
	PlanNoBlock = "NO_BLOCK_FOUND"
)

// TakeoverPlanTime is the longest that a plan takes. It reads etcd and this node's journals,
// so it gets more than ioTimeout. planAnswer of it is kept for the answer.
const (
	TakeoverPlanTime = 20 * time.Second
	planAnswer       = 2 * time.Second
	maxPlanFrame     = 128 << 10
)

// TakeoverPlanRequest is what the operator names. Each may be empty: the plan then lists it as
// missing, and shows what it found.
type TakeoverPlanRequest struct {
	Version   int    `json:"version"`
	Operation string `json:"operation"`
	Volume    string `json:"volume,omitempty"`
	LostNode  string `json:"lost_node,omitempty"`
	Authority string `json:"authority,omitempty"`
}

// TakeoverPlan is what was found, what blocks a takeover, and what this node cannot know.
type TakeoverPlan struct {
	Note     string        `json:"note"`
	Verdict  string        `json:"verdict"`
	At       string        `json:"at"`
	Blocks   []PlanLine    `json:"blocks"`
	NotKnown []PlanLine    `json:"not_known"`
	Found    TakeoverFound `json:"found"`
}

// PlanLine is one thing that blocks, or that is not known, by its name. Needs is what a person does.
type PlanLine struct {
	Name   string `json:"name"`
	Reason string `json:"reason"`
	Needs  string `json:"needs"`
}

// TakeoverFound are the facts behind a plan. Role is "A", "B", "C" (another node of S) or
// "none". Installed says whether this node runs under the authority that is shown; if not, it
// is the one of its authority file. A part that could not be read is not there, and Blocks or
// NotKnown says why. TakenOver says that a takeover made the authority: the first one of a volume, and one that a rollback began, have none behind them.
type TakeoverFound struct {
	Node            string        `json:"node"`
	Launch          string        `json:"launch"`
	Role            string        `json:"role"`
	Installed       bool          `json:"installed"`
	Authority       string        `json:"authority,omitempty"`
	ManifestVersion uint64        `json:"manifest_version,omitempty"`
	TakenOver       bool          `json:"taken_over"`
	Volumes         []PlanVolume  `json:"volumes,omitempty"`
	A               *PlanLaunch   `json:"a,omitempty"`
	B               *PlanLaunch   `json:"b,omitempty"`
	Sessions        []PlanSession `json:"sessions"`
	Pair            *PlanPair     `json:"intended_pair,omitempty"`
	NamelessEnd     bool          `json:"all_origin_nameless_end"`
	Retirement      bool          `json:"all_origin_retirement"`
	Etcd            *PlanEtcd     `json:"etcd,omitempty"`
	Slots           PlanSlots     `json:"slots"`
}

// PlanVolume is one volume of the installed closure.
type PlanVolume struct {
	Volume        string `json:"volume"`
	Epoch         uint64 `json:"epoch"`
	Configuration string `json:"configuration"`
}

// PlanLaunch is a node and one of its launches.
type PlanLaunch struct {
	Node   string `json:"node"`
	Launch string `json:"launch"`
}

// PlanSession is a node that has a session with this one now. That none is there proves nothing.
type PlanSession struct {
	PlanLaunch
	Ready bool `json:"ready"`
}

// PlanPair is the pair of the next authority that D1 would choose now.
type PlanPair struct {
	A PlanLaunch `json:"a"`
	B PlanLaunch `json:"b"`
}

// PlanEtcd is what etcd has. NextEpoch is the one that a reservation would get.
type PlanEtcd struct {
	PolicyRevision     int64  `json:"policy_revision,omitempty"`
	RegistryRevision   uint64 `json:"registry_revision,omitempty"`
	GrantRevision      int64  `json:"grant_revision,omitempty"`
	GrantEpoch         uint64 `json:"grant_epoch,omitempty"`
	GrantConfiguration string `json:"grant_configuration,omitempty"`
	ActivationRevision int64  `json:"activation_revision,omitempty"`
	ActivatedAuthority string `json:"activated_authority,omitempty"`
	ReservedBy         string `json:"reserved_by,omitempty"`
	ReservedEpoch      uint64 `json:"reserved_epoch,omitempty"`
	NextEpoch          uint64 `json:"next_epoch,omitempty"`
}

// PlanSlots are the slots that this node's disk and memory know. AtLeast is the highest one:
// another node may know a higher one, and never does it say that there is none above. All says
// that every frame of every stream here was read. After is how many follow Checkpoint, the slot
// of the last checkpoint on this node that can be used, or with transactions of the last agreed start, zero for none.
type PlanSlots struct {
	AtLeast        uint64       `json:"at_least"`
	Selected       uint64       `json:"selected_at_least"`
	All            bool         `json:"all_frames_here_read"`
	Checkpoint     uint64       `json:"checkpoint"`
	After          uint64       `json:"after_checkpoint"`
	Limit          uint64       `json:"limit"`
	Streams        []PlanStream `json:"streams"`
	StreamsOmitted int          `json:"streams_omitted,omitempty"`
}

// PlanStream is one stream on this node's disk: its frames First to Through, and the highest slot
// that one of those that were read names.
type PlanStream struct {
	Origin  string `json:"origin"`
	Journal string `json:"journal"`
	First   uint64 `json:"first,omitempty"`
	Through uint64 `json:"through"`
	Slot    uint64 `json:"slot"`
	Unknown string `json:"unknown,omitempty"`
}

// serveTakeoverPlan answers raw if it names the operation and the hook is set. One plan runs at
// a time, so that whoever asks in a loop does not keep the disk busy.
func (s *Server) serveTakeoverPlan(c *net.UnixConn, peer Peer, raw []byte) bool {
	var head struct {
		Operation string `json:"operation"`
	}
	if s.config.TakeoverPlan == nil || json.Unmarshal(raw, &head) != nil || head.Operation != OpTakeoverPlan {
		return false
	}
	if c.SetDeadline(time.Now().Add(TakeoverPlanTime)) != nil {
		return true
	}
	ctx, cancel := context.WithTimeout(context.Background(), TakeoverPlanTime-planAnswer)
	defer cancel()
	response := s.takeoverPlan(ctx, peer, raw)
	if c.SetDeadline(time.Now().Add(ioTimeout)) != nil { // whoever does not read holds up no end
		return true
	}
	if err := writeFrameLimit(c, response, maxPlanFrame); err != nil {
		_ = writeFrame(c, Response{Version: protocolVersion, Error: "takeover plan exceeds admin bound"})
	}
	return true
}

func (s *Server) takeoverPlan(ctx context.Context, peer Peer, raw []byte) Response {
	response := Response{Version: protocolVersion}
	if !s.authorized(peer, Read) {
		response.Error = "permission denied"
		return response
	}
	var r TakeoverPlanRequest
	keys, err := StrictJSONKeys(raw, maxFrame, &r)
	exact := []string{"version", "operation", "volume", "lost_node", "authority"}
	other := func(k string) bool { return !slices.Contains(exact, k) } // also another spelling
	bad := func(v string) bool { return v != "" && !validTarget(v) }
	if err != nil || slices.ContainsFunc(keys, other) || r.Version != protocolVersion || slices.ContainsFunc([]string{r.Volume, r.LostNode, r.Authority}, bad) {
		response.Error = "invalid request"
		return response
	}
	plan, err := s.planInTime(ctx, r)
	if err != nil {
		response.Error = "takeover plan unavailable: " + err.Error()
		return response
	}
	response.TakeoverPlan = &plan
	return response
}

// planTurn lets one plan run at a time. left says that its asker had to go without it.
type planTurn struct {
	mu    sync.Mutex
	n     uint64 // counts the plans
	runs  bool
	left  bool
	since time.Time
}

func (p *planTurn) take() (n uint64, err error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	switch at := p.since.UTC().Format(time.RFC3339); {
	case p.left:
		return 0, fmt.Errorf("PLAN_HANGS: the plan that began at %s did not return, most likely as a disk or an install of this node hangs; there is no other one before it does", at)
	case p.runs:
		return 0, fmt.Errorf("another takeover plan is being made since %s; ask again", at)
	}
	p.n, p.runs, p.since = p.n+1, true, time.Now()
	return p.n, nil
}

func (p *planTurn) over() {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.runs, p.left = false, false
}

// leave notes that nobody waits for plan n any more, unless it is over at this moment.
func (p *planTurn) leave(n uint64) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.left = p.left || p.runs && p.n == n
}

// planInTime runs the hook by itself and leaves it behind at the end of ctx or of the server: a call
// to a disk that hangs hears no context, and neither the asker nor the end of the daemon waits for it.
func (s *Server) planInTime(ctx context.Context, r TakeoverPlanRequest) (TakeoverPlan, error) {
	n, err := s.planning.take()
	if err != nil {
		return TakeoverPlan{}, err
	}
	type answer struct {
		plan TakeoverPlan
		err  error
	}
	told := make(chan answer, 1)
	go func() {
		plan, err := s.config.TakeoverPlan(ctx, r)
		s.planning.over()
		told <- answer{plan, err}
	}()
	select {
	case a := <-told:
		return a.plan, a.err
	case <-ctx.Done():
		s.planning.leave(n)
		return TakeoverPlan{}, errors.New("PLAN_HANGS: it did not return in its time, most likely as a disk or an install of this node hangs")
	case <-s.closing:
		return TakeoverPlan{}, errors.New("the daemon ends")
	}
}

// CallTakeoverPlan asks the daemon at the private socket path for a plan, after the same
// server checks as Call.
func CallTakeoverPlan(ctx context.Context, path string, r TakeoverPlanRequest) (TakeoverPlan, error) {
	r.Version, r.Operation = protocolVersion, OpTakeoverPlan
	c, err := dialPrivate(ctx, path, 0)
	if err != nil {
		return TakeoverPlan{}, err
	}
	defer func() { _ = c.Close() }()
	if err := c.SetDeadline(time.Now().Add(TakeoverPlanTime)); err != nil {
		return TakeoverPlan{}, err
	}
	stop := context.AfterFunc(ctx, func() { _ = c.Close() })
	defer stop()
	if err := writeFrame(c, r); err != nil {
		return TakeoverPlan{}, err
	}
	raw, err := readFrameLimit(c, maxPlanFrame)
	if err != nil {
		return TakeoverPlan{}, err
	}
	var response Response
	if err := json.Unmarshal(raw, &response); err != nil {
		return TakeoverPlan{}, err
	}
	switch {
	case response.Version != protocolVersion:
		return TakeoverPlan{}, fmt.Errorf("unsupported admin response")
	case response.Error != "":
		return TakeoverPlan{}, errors.New(response.Error)
	case response.TakeoverPlan == nil:
		return TakeoverPlan{}, errors.New("admin answer without a takeover plan")
	}
	return *response.TakeoverPlan, nil
}
