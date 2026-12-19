package hostreg

import (
	"bytes"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"git.buetow.org/homelabfs/internal/admin"
	"git.buetow.org/homelabfs/internal/emergency/gate"
	em "git.buetow.org/homelabfs/internal/journal/emergency"
	"golang.org/x/sys/unix"
)

// The boot witness is <witness>/BOOT: the highest emergency control state
// this node durably witnessed (gate.Witness), as one strict canonical JSON
// object. It is replaced by a temporary file, file sync, rename and
// directory sync, so a reader sees the old or the new witness, never a
// part. An enrollment step writes the first one; the daemon never creates
// a witness where none exists (plan Q7).
const (
	WitnessName   = "BOOT"
	witnessTemp   = "BOOT.tmp"
	WitnessSchema = "homelabfs.emergency-witness/1"
	maxWitness    = 4 << 10
)

// ErrNoWitness means the witness file does not exist.
var ErrNoWitness = errors.New("hostreg: no boot witness")

type witnessDoc struct {
	Schema        string `json:"schema"`
	Registry      string `json:"registry"`
	Revision      string `json:"revision"`
	ControlLength string `json:"control_length"`
	ControlSHA256 string `json:"control_sha256"`
	GuardRevision string `json:"guard_revision"`
}

func uuidString(u em.UUID) string {
	h := hex.EncodeToString(u[:])
	return h[:8] + "-" + h[8:12] + "-" + h[12:16] + "-" + h[16:20] + "-" + h[20:]
}

func parseUUID(s string) (em.UUID, error) {
	var u em.UUID
	if err := admin.CheckUUID(s); err != nil {
		return u, err
	}
	raw, err := hex.DecodeString(strings.ReplaceAll(s, "-", ""))
	if err != nil || len(raw) != len(u) {
		return u, fmt.Errorf("hostreg: UUID %q", s)
	}
	copy(u[:], raw)
	return u, nil
}

// EncodeWitness returns the canonical bytes of a complete witness. The
// zero witness has no file form.
func EncodeWitness(w gate.Witness) ([]byte, error) {
	if w.Registry.IsZero() || w.Revision == 0 || w.GuardRevision == 0 || w.Control.Kind != em.KindControl || w.Control.Length == 0 {
		return nil, errors.New("hostreg: incomplete witness")
	}
	raw, err := json.Marshal(witnessDoc{Schema: WitnessSchema, Registry: uuidString(w.Registry),
		Revision: strconv.FormatUint(w.Revision, 10), ControlLength: strconv.FormatUint(uint64(w.Control.Length), 10),
		ControlSHA256: hex.EncodeToString(w.Control.SHA256[:]), GuardRevision: strconv.FormatUint(w.GuardRevision, 10)})
	if err != nil {
		return nil, err
	}
	return admin.CanonicalJSON(raw)
}

// DecodeWitness accepts only exact canonical witness bytes.
func DecodeWitness(data []byte) (gate.Witness, error) {
	var d witnessDoc
	if _, err := admin.StrictJSONKeys(data, maxWitness, &d); err != nil {
		return gate.Witness{}, err
	}
	if d.Schema != WitnessSchema {
		return gate.Witness{}, fmt.Errorf("hostreg: witness schema %q", d.Schema)
	}
	var w gate.Witness
	var err error
	if w.Registry, err = parseUUID(d.Registry); err != nil {
		return gate.Witness{}, err
	}
	for _, n := range []struct {
		s    string
		bits int
		set  func(uint64)
	}{{d.Revision, 64, func(v uint64) { w.Revision = v }}, {d.GuardRevision, 64, func(v uint64) { w.GuardRevision = v }},
		{d.ControlLength, 32, func(v uint64) { w.Control.Length = uint32(v) }}} {
		if err := admin.CheckU64(n.s); err != nil {
			return gate.Witness{}, err
		}
		v, err := strconv.ParseUint(n.s, 10, n.bits)
		if err != nil {
			return gate.Witness{}, err
		}
		n.set(v)
	}
	if err := admin.CheckHash(d.ControlSHA256); err != nil {
		return gate.Witness{}, err
	}
	sum, _ := hex.DecodeString(d.ControlSHA256)
	copy(w.Control.SHA256[:], sum)
	w.Control.Kind = em.KindControl
	again, err := EncodeWitness(w)
	if err != nil {
		return gate.Witness{}, err
	}
	if !bytes.Equal(again, data) {
		return gate.Witness{}, errors.New("hostreg: noncanonical witness")
	}
	return w, nil
}

// ReadWitness reads <dir>/BOOT. A missing file is ErrNoWitness; a symlink,
// a file of another owner or with group or other write, and any byte that
// is not the canonical witness refuse.
func ReadWitness(dir string, uid uint32) (gate.Witness, error) {
	f, err := os.OpenFile(filepath.Join(dir, WitnessName), os.O_RDONLY|unix.O_NOFOLLOW, 0)
	if errors.Is(err, os.ErrNotExist) {
		return gate.Witness{}, ErrNoWitness
	}
	if err != nil {
		return gate.Witness{}, err
	}
	defer func() { _ = f.Close() }()
	var st unix.Stat_t
	if err := unix.Fstat(int(f.Fd()), &st); err != nil {
		return gate.Witness{}, err
	}
	if st.Mode&unix.S_IFMT != unix.S_IFREG || st.Uid != uid || st.Mode&0o022 != 0 {
		return gate.Witness{}, errors.New("hostreg: boot witness must be a regular file owned by the daemon uid with no group or other write")
	}
	raw, err := io.ReadAll(io.LimitReader(f, maxWitness+1))
	if err != nil {
		return gate.Witness{}, err
	}
	return DecodeWitness(raw)
}

// witnessHook is called before each step of WriteWitness; tests use it to
// stop a write part way. Nil outside tests.
var witnessHook func(step string) error

func witnessStep(step string) error {
	if witnessHook == nil {
		return nil
	}
	return witnessHook(step)
}

// WriteWitness durably replaces <dir>/BOOT with w: temporary file, file
// sync, rename, directory sync. Any failure leaves the old witness (or
// none) in place and is an error; the caller refuses the boot.
func WriteWitness(dir string, w gate.Witness) (retErr error) {
	raw, err := EncodeWitness(w)
	if err != nil {
		return err
	}
	if err := witnessStep("create"); err != nil {
		return err
	}
	temp := filepath.Join(dir, witnessTemp)
	f, err := os.OpenFile(temp, os.O_WRONLY|os.O_CREATE|os.O_TRUNC|unix.O_NOFOLLOW, 0o600)
	if err != nil {
		return err
	}
	defer func() {
		if f != nil {
			retErr = errors.Join(retErr, f.Close())
		}
	}()
	if _, err := f.Write(raw); err != nil {
		return err
	}
	if err := witnessStep("sync"); err != nil {
		return err
	}
	if err := f.Sync(); err != nil {
		return err
	}
	err, f = f.Close(), nil
	if err != nil {
		return err
	}
	if err := witnessStep("rename"); err != nil {
		return err
	}
	if err := os.Rename(temp, filepath.Join(dir, WitnessName)); err != nil {
		return err
	}
	d, err := os.Open(dir)
	if err != nil {
		return err
	}
	defer func() { retErr = errors.Join(retErr, d.Close()) }()
	return d.Sync()
}
