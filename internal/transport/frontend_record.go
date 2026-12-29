package transport

import (
	"bytes"
	"crypto/sha256"
	"encoding/binary"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
)

// Forwarding for a kernel client (the mount profile of the lab export): A
// hands C the client's whole RPC call record, and C's NFS server answers it.
// Neither side keeps a call's steps or an observation here. As with
// FrontendCall, a lost answer never means that the call did not run.

// frontendRecord is the longest RPC record: 16 KiB of data and its headers.
const frontendRecord = frontendWrite + 1024

// FrontendRecord is one RPC call record, without its record mark.
type FrontendRecord struct {
	Header record.ControlHeader
	ID     fsapi.UUID
	Body   []byte
}

// FrontendAnswer is C's reply record to exactly one FrontendRecord. An empty
// Body says that C gives no reply, and A then ends the client's connection.
type FrontendAnswer struct {
	Header record.ControlHeader
	ID     fsapi.UUID
	Call   record.Hash
	Body   []byte
}

// NewFrontendAnswer binds body to the complete call. It owns its bytes.
func NewFrontendAnswer(c FrontendRecord, body []byte) (FrontendAnswer, error) {
	raw, err := EncodeFrontend(c)
	if err != nil || len(body) > frontendRecord {
		return FrontendAnswer{}, errFrontend
	}
	return FrontendAnswer{reverseFrontend(c.Header), c.ID, sha256.Sum256(raw), bytes.Clone(body)}, nil
}

// CheckFrontendAnswer matches a decoded answer against the original call.
func CheckFrontendAnswer(c FrontendRecord, a FrontendAnswer) error {
	raw, err := EncodeFrontend(c)
	if err != nil || a.Header != reverseFrontend(c.Header) || a.ID != c.ID || a.Call != sha256.Sum256(raw) || len(a.Body) > frontendRecord {
		return errFrontend
	}
	return nil
}

func (p frontendPrefix) decodeRecord(b []byte) (frontendPrefix, any, error) {
	var call record.Hash
	if p.Tag == frontendAnswerTag {
		if len(b) < len(call) || record.Hash(b[:len(call)]) == call {
			return p, nil, errFrontend
		}
		b = b[copy(call[:], b):]
	}
	if len(b) < 4 || len(b)-4 > frontendRecord || int(binary.BigEndian.Uint32(b)) != len(b)-4 {
		return p, nil, errFrontend
	}
	body := bytes.Clone(b[4:])
	if p.Tag == frontendAnswerTag {
		return p, FrontendAnswer{p.Header, p.ID, call, body}, nil
	}
	if len(body) == 0 {
		return p, nil, errFrontend
	}
	return p, FrontendRecord{p.Header, p.ID, body}, nil
}
