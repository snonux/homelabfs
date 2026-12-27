package daemoncli

// How a daemon and its supervisor make sure that they mean the same configuration (task mc5).
// The daemon reads the files itself, a moment after the supervisor checked them. For the one
// automatic restart it must have read exactly the same: a changed trim, for example, cannot be
// taken back once a daemon has run with it.

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
)

// checkedEnv carries the digest from the supervisor to the daemon of an automatic restart. No
// other start has it.
const checkedEnv = "HOMELABFS_SUPERVISE_CHECKED"

var errNotChecked = errors.New("not started: the configuration, or a certificate or key file that it names, is not the one that the supervisor checked for the automatic restart")

// checkedDigest is over the values that a process uses, not over the bytes of the two files, so
// nothing is read twice. The certificates and keys count with their content: the daemon reads
// them only at its start.
func checkedDigest(c Config, f csiFile) (string, error) {
	names := []string{f.APICert, f.APIKey, f.APIClientCA, f.EtcdCA, f.EtcdCert, f.EtcdKey}
	sums := make([][sha256.Size]byte, len(names))
	for i, name := range names {
		raw, err := os.ReadFile(name)
		if err != nil {
			return "", err
		}
		sums[i] = sha256.Sum256(raw)
	}
	values := []any{c, f, sums}
	// Views are copied from the main configuration. The CSI file's JSON
	// deliberately omits them. Bind the effective list as well as the
	// configured one, keeping the single-view digest byte-for-byte.
	if len(f.Views) != 0 {
		values = append(values, f.Views)
	}
	raw, err := json.Marshal(values)
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:]), nil
}

// asChecked compares what this daemon read with what the supervisor checked. It is called
// before the volume is opened, and again when all certificates and keys were read. After an
// operator's start it refuses nothing: the ready line says what was read.
func (d *csiServe) asChecked() error {
	want := os.Getenv(checkedEnv)
	if want == "" && d.tell == nil {
		return nil
	}
	now, err := checkedDigest(d.c, d.h.file)
	if want != "" && (err != nil || now != want) {
		return errors.Join(errNotChecked, err)
	}
	if err != nil || d.checked != "" && d.checked != now {
		now = "unknown" // equals no digest, so no automatic restart follows this daemon
	}
	d.checked = now
	return nil
}

// statProgram looks at the daemon's program. Tests replace it.
var statProgram = os.Stat

// canStart is a look at the daemon's program before an operator's start: is there a file that
// somebody may execute? If the package was removed, a daemon that serves goes on and refuse-all
// keeps its listener. It does not read the file: one that is cut or foreign fails at the start,
// and the export then refuses. Like sameProgram it can hang on a disk.
func canStart(config string) error {
	cmd, err := superviseChild(config)
	if err != nil {
		return err
	}
	st, err := statProgram(cmd.Path)
	if err != nil {
		return err
	}
	if !st.Mode().IsRegular() || st.Mode().Perm()&0o111 == 0 {
		return fmt.Errorf("%s is no program", cmd.Path)
	}
	return nil
}

// lookAtProgram is sameProgram with a bound, for the supervisor's loop: signals and the
// deadline wait at most superviseCheck for it. A look that hangs keeps the slot of the volume,
// and every start needs that, so SIGHUP starts nothing until the disk answers.
func (s *supervisor) lookAtProgram(name string) error {
	_, err := within(&s.volume, "the look at the daemon's program", func() (struct{}, error) { return struct{}{}, s.sameProgram(name) }, nil)
	return err
}

// sameProgram requires the file that the last daemon was started from. It can hang on a disk.
func (s *supervisor) sameProgram(name string) error {
	st, err := statProgram(name)
	if err != nil {
		return err
	}
	if was := s.program; was == nil || !os.SameFile(was, st) || !was.ModTime().Equal(st.ModTime()) || was.Size() != st.Size() {
		return fmt.Errorf("%s was replaced since the daemon was started; only SIGHUP starts another version", name)
	}
	return nil
}
