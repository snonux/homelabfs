package admin

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"
	"unicode/utf8"

	"golang.org/x/sys/unix"
)

// Call verifies the private socket and its kernel peer before exchanging one request.
func Call(ctx context.Context, path string, request Request) (Response, error) {
	return callProcess(ctx, path, request, 0)
}

// CallProcess additionally requires the actual connected server's kernel PID.
// Callers must retain the unreaped child throughout this call so its PID cannot
// be reused. Unsupported credential ABIs and absent/mismatched PIDs fail closed
// before any request is sent; same UID and matching status are not substitutes.
func CallProcess(ctx context.Context, path string, request Request, pid int) (Response, error) {
	if pid <= 1 {
		return Response{}, fmt.Errorf("expected owned server PID must exceed one")
	}
	return callProcess(ctx, path, request, pid)
}

// ServerPID returns the kernel's PID of the process that listens on the socket. It
// sends nothing, so a server that hangs is named too.
func ServerPID(ctx context.Context, path string) (int, error) {
	c, err := dialPrivate(ctx, path, 0)
	if err != nil {
		return 0, err
	}
	defer func() { _ = c.Close() }()
	peer, err := credentials(c)
	if err != nil {
		return 0, err
	}
	if peer.PID == nil {
		return 0, fmt.Errorf("the kernel names no PID for the admin server")
	}
	return int(*peer.PID), nil
}

func callProcess(ctx context.Context, path string, request Request, expectedPID int) (Response, error) {
	return exchange(ctx, path, request, expectedPID)
}

// ErrNoAnswer: the request was sent, and nothing or nothing readable came back. The server may
// have done what it asked for.
var ErrNoAnswer = errors.New("no usable answer from the daemon")

// exchange sends one request of any type within the admin1.0 frame bound.
func exchange(ctx context.Context, path string, request any, expectedPID int) (Response, error) {
	return exchangeWithin(ctx, path, request, expectedPID, ioTimeout)
}

// exchangeWithin is exchange for a request whose answer may take up to limit.
func exchangeWithin(ctx context.Context, path string, request any, expectedPID int, limit time.Duration) (Response, error) {
	var response Response
	c, err := dialPrivate(ctx, path, expectedPID)
	if err != nil {
		return response, err
	}
	defer func() { _ = c.Close() }()
	if err := exchangeDeadline(ctx, c, limit); err != nil {
		return response, err
	}
	stop := context.AfterFunc(ctx, func() { _ = c.Close() })
	defer stop()
	if err := writeFrame(c, request); err != nil {
		return response, err
	}
	// From here on the daemon may have done what was asked.
	raw, err := readFrame(c)
	if err == nil {
		err = json.Unmarshal(raw, &response)
	}
	if err == nil && response.Version != protocolVersion {
		err = errors.New("unsupported admin response")
	}
	if err != nil {
		return Response{}, fmt.Errorf("%w: %w", ErrNoAnswer, err)
	}
	if response.Error != "" {
		return response, errors.New(response.Error)
	}
	return response, nil
}

// MarshalJSON always carries an explicit enabled value for a fault toggle,
// including false, while status carries no control fields.
func (r Request) MarshalJSON() ([]byte, error) {
	type wire struct {
		Version            int    `json:"version"`
		Operation          string `json:"operation"`
		Fault              string `json:"fault,omitempty"`
		Enabled            *bool  `json:"enabled,omitempty"`
		ExpectedNode       string `json:"expected_node,omitempty"`
		ExpectedVolume     string `json:"expected_volume,omitempty"`
		ExpectedGeneration string `json:"expected_generation,omitempty"`
	}
	var enabled *bool
	if r.Operation == "test-fault" {
		value := r.Enabled
		enabled = &value
	}
	return json.Marshal(wire{Version: r.Version, Operation: r.Operation, Fault: r.Fault, Enabled: enabled, ExpectedNode: r.ExpectedNode, ExpectedVolume: r.ExpectedVolume, ExpectedGeneration: r.ExpectedGeneration})
}

// errNoFrame: the time was over, or the peer closed, before its first byte.
var errNoFrame = errors.New("no admin frame came")

func readFrame(r io.Reader) ([]byte, error) {
	raw, err := bufio.NewReaderSize(io.LimitReader(r, maxFrame+1), maxFrame+1).ReadSlice('\n')
	if err != nil && len(raw) == 0 {
		return nil, fmt.Errorf("%w: %w", errNoFrame, err)
	}
	if err != nil || len(raw) > maxFrame {
		return nil, fmt.Errorf("admin frame must be one newline-terminated JSON object, at most %d bytes", maxFrame)
	}
	if !utf8.Valid(raw) {
		return nil, fmt.Errorf("invalid admin UTF-8")
	}
	return raw, nil
}
func writeFrame(w io.Writer, value any) error {
	raw, err := json.Marshal(value)
	if err != nil {
		return err
	}
	if len(raw)+1 > maxFrame {
		return fmt.Errorf("admin response exceeds bound")
	}
	n, err := w.Write(append(raw, '\n'))
	if err == nil && n != len(raw)+1 {
		return io.ErrShortWrite
	}
	return err
}
func decodeRequest(raw []byte) (Request, error) {
	var request Request
	d := json.NewDecoder(bytes.NewReader(raw))
	t, err := d.Token()
	if err != nil || t != json.Delim('{') {
		return request, fmt.Errorf("expected request object")
	}
	seen := map[string]bool{}
	for d.More() {
		t, err := d.Token()
		if err != nil {
			return request, err
		}
		k, ok := t.(string)
		if !ok || seen[k] || k != "version" && k != "operation" && k != "fault" && k != "enabled" && k != "expected_node" && k != "expected_volume" && k != "expected_generation" {
			return request, fmt.Errorf("unknown/duplicate request field")
		}
		seen[k] = true
		var value json.RawMessage
		if err := d.Decode(&value); err != nil {
			return request, err
		}
		if bytes.Equal(bytes.TrimSpace(value), []byte("null")) {
			return request, fmt.Errorf("null request field")
		}
	}
	d = json.NewDecoder(bytes.NewReader(raw))
	d.DisallowUnknownFields()
	if err := d.Decode(&request); err != nil {
		return request, err
	}
	if err := d.Decode(new(any)); err != io.EOF {
		return request, fmt.Errorf("trailing request data")
	}
	if request.Version != protocolVersion || request.Operation == "" || len(request.Operation) > 64 || len(request.Fault) > 64 {
		return request, fmt.Errorf("invalid request version/operation")
	}
	if request.Operation == "status" && (seen["fault"] || seen["enabled"] || seen["expected_node"] || seen["expected_volume"] || seen["expected_generation"]) {
		return request, fmt.Errorf("status has no control fields")
	}
	if request.Operation == "test-fault" && (!seen["fault"] || !seen["enabled"] || request.Fault == "") {
		return request, fmt.Errorf("test-fault requires fault and enabled")
	}
	expected := seen["expected_node"] || seen["expected_volume"] || seen["expected_generation"]
	if expected && (!seen["expected_node"] || !seen["expected_volume"] || !seen["expected_generation"] || request.ExpectedNode == "" || request.ExpectedVolume == "" || request.ExpectedGeneration == "") {
		return request, fmt.Errorf("expected target requires all three nonempty identity fields")
	}
	for _, value := range []string{request.ExpectedNode, request.ExpectedVolume, request.ExpectedGeneration} {
		if len(value) > 64 || strings.IndexFunc(value, func(r rune) bool { return r < 0x20 || r == 0x7f }) >= 0 {
			return request, fmt.Errorf("expected target identity is invalid or oversized")
		}
	}
	return request, nil
}
func privateParent(path string) error {
	if err := realParents(path); err != nil {
		return err
	}
	var st unix.Stat_t
	if err := unix.Lstat(filepath.Dir(path), &st); err != nil {
		return err
	}
	if st.Mode != unix.S_IFDIR|0o700 || st.Uid != uint32(os.Geteuid()) {
		return fmt.Errorf("admin directory must be owned mode 0700")
	}
	return nil
}

// realParents refuses a path that is not clean and absolute, and one with a link on the way.
func realParents(path string) error {
	if !filepath.IsAbs(path) || filepath.Clean(path) != path {
		return fmt.Errorf("admin socket path must be clean and absolute")
	}
	for p := filepath.Dir(path); ; p = filepath.Dir(p) {
		var st unix.Stat_t
		if err := unix.Lstat(p, &st); err != nil {
			return err
		}
		if st.Mode&unix.S_IFMT != unix.S_IFDIR {
			return fmt.Errorf("admin parent is not a real directory")
		}
		if p == "/" {
			break
		}
	}
	return nil
}
func privateSocket(path string) error {
	if err := privateParent(path); err != nil {
		return err
	}
	var st unix.Stat_t
	if err := unix.Lstat(path, &st); err != nil {
		return err
	}
	if st.Mode != unix.S_IFSOCK|0o600 || st.Uid != uint32(os.Geteuid()) {
		return fmt.Errorf("admin socket must be owned mode 0600")
	}
	return nil
}
