package vfs

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
)

// The steps after which PublishFile calls its hook.
const (
	PublishSpooled = "tmp"  // temp is written and synced
	PublishRenamed = "link" // temp has its final name
	PublishSynced  = "sync" // the final name is durable
)

// PublishFile makes data durable as the private file name: it writes and syncs
// temp, renames it to name and syncs the directory. So neither a crash nor a
// failed write shows name unfinished: it is absent, or what it was before, or
// complete.
//
// temp lies in the same directory. A leftover of an earlier attempt under that
// name is removed first, so a fixed name does not block a retry; whoever lists
// the directory must expect one. PublishFile replaces an existing name: a caller
// that must not do so checks first, and is the directory's only writer.
//
// An error before the rename leaves name as it was. From the rename on, name
// can be complete without being durable; the caller must treat it as uncertain.
// step, when set, runs after each step, and its error ends the publication.
func PublishFile(ctx context.Context, fsys FS, temp, name string, data []byte, step func(string) error) error {
	if step == nil {
		step = func(string) error { return nil }
	}
	if path.Dir(temp) != path.Dir(name) || temp == name {
		return fmt.Errorf("publish %s: the temporary name %s must be another one in the same directory: %w", name, temp, fs.ErrInvalid)
	}
	if err := writeTemp(ctx, fsys, temp, data); err != nil {
		return err
	}
	if err := step(PublishSpooled); err != nil {
		return err
	}
	if err := fsys.Rename(ctx, temp, name); err != nil {
		return err
	}
	if err := step(PublishRenamed); err != nil {
		return err
	}
	if err := fsys.SyncDir(ctx, path.Dir(name)); err != nil {
		return err
	}
	return step(PublishSynced)
}

// writeTemp creates name exclusively, writes data and syncs the file.
func writeTemp(ctx context.Context, fsys FS, name string, data []byte) (retErr error) {
	const flag = os.O_WRONLY | os.O_CREATE | os.O_EXCL
	f, err := fsys.Open(ctx, name, flag, 0o600)
	if errors.Is(err, fs.ErrExist) {
		if err := fsys.Unlink(ctx, name); err != nil {
			return err
		}
		f, err = fsys.Open(ctx, name, flag, 0o600)
	}
	if err != nil {
		return err
	}
	defer func() { retErr = errors.Join(retErr, f.Close()) }()
	n, err := f.WriteAt(ctx, data, 0)
	if err != nil {
		return err
	}
	if n != len(data) {
		return io.ErrShortWrite
	}
	return f.Sync(ctx)
}

// UnfinishedJSON tells whether raw ends before its JSON value does, as a file
// does whose writer was cut: it is empty or only a beginning. Other damage, such
// as zeros at the end, is not unfinished.
func UnfinishedJSON(raw []byte) bool {
	var v json.RawMessage
	err := json.Unmarshal(raw, &v)
	var syntax *json.SyntaxError
	return errors.As(err, &syntax) && syntax.Offset >= int64(len(raw)) && syntax.Error() == "unexpected end of JSON input"
}
