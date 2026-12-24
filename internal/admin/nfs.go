package admin

import "context"

// nfsOperation is the opt-in NFS front-end observation (task 855, NFS5).
// Without a Config.NFS hook, the default, it is an unrecognized operation
// exactly as before: denied and audited like every other unknown name.
const nfsOperation = "nfs"

// NFS is the daemon's NFS front-end observation: its configuration, the
// serving authority and the front end's counters. It is local observation,
// not authority: no field opens a gate. DomainClosed is
// nfsfront.Authority.Quiesced, the front end's cache domain only; a
// guest's page cache lies outside it (docs/NFS-guest-path.md, Cache
// domain rule).
type NFS struct {
	Enabled        bool   `json:"enabled"`
	Listen         string `json:"listen"`
	Client         string `json:"client"`
	MaxConnections int    `json:"max_connections"`
	LogicalBytes   int64  `json:"logical_bytes"`
	Epoch          uint64 `json:"epoch"`
	Serving        bool   `json:"serving"`
	DomainClosed   bool   `json:"domain_closed"`
	Open           uint64 `json:"open_connections"`
	Accepted       uint64 `json:"accepted_connections"`
	Refused        uint64 `json:"refused_connections"`
	Limited        uint64 `json:"limited_connections"`
	Calls          uint64 `json:"calls"`
	Jukebox        uint64 `json:"jukebox_replies"`
	Dropped        uint64 `json:"dropped_replies"`
	// Leaked counts service references the front end failed to drop
	// (nfsfront.Server.LeakedReferences, task q55). They count against the
	// service's lookup and handle limits until the volume closes.
	Leaked uint64 `json:"leaked_references"`
	// RootFileID is the inode number that a client sees for the export's root
	// (nfsfront.Server.RootFileID).
	RootFileID uint64 `json:"root_file_id"`
	// BinarySHA256 is the digest of the program that the daemon runs; the installed file
	// may be another one by now. The daemon takes it after its export answers, so it is
	// absent at first, and for good if it could not be taken.
	BinarySHA256 string `json:"binary_sha256,omitempty"`
	// CSI is what nfs-supervise asks a daemon under nfs_csi; absent without that key.
	CSI *NFSCSI `json:"csi,omitempty"`
	// ReserveBytes is how much of the volume's disk must be free for a command that grows the
	// volume, besides what the command itself takes; below it such a command gets NO_SPACE
	// (fsservice.Service.DiskReserve). As of the last command; absent while it is not known.
	ReserveBytes *uint64 `json:"reserve_bytes,omitempty"`
}

// NFSCSI is read without the volume's worker or a disk, so it is answered while they hang.
type NFSCSI struct {
	// OperationMS is how long the volume's worker has been in its present operation, 0
	// while it is idle.
	OperationMS int64 `json:"operation_ms"`
	// ClaimIOStage is the recorded stage that got NFS3ERR_IO because of its claim, now or
	// in an earlier lifetime, or 0. It is set too while that cannot be recorded; then the
	// answer is NFS3ERR_JUKEBOX.
	ClaimIOStage uint64 `json:"claim_io_stage,omitempty"`
	// Answer is what the export answers now (csihostapi.Answer): serving, waiting or
	// refusing. Absent without nfs_restart_after_kill.
	Answer string `json:"answer,omitempty"`
}

// nfsResponse answers an authorized nfs read. A request with control
// fields and a failing hook report an error, never a partial observation.
func (s *Server) nfsResponse(ctx context.Context, r Request) Response {
	response := Response{Version: protocolVersion}
	if r.Fault != "" || r.Enabled || r.ExpectedNode != "" || r.ExpectedVolume != "" || r.ExpectedGeneration != "" {
		response.Error = "nfs has no control fields"
		return response
	}
	n, err := s.config.NFS(ctx)
	if err != nil {
		response.Error = "nfs unavailable"
		return response
	}
	response.NFS = &n
	return response
}
