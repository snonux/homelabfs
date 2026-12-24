package apply

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io/fs"
	"sync"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/journal/segment"
	"git.buetow.org/homelabfs/internal/storage"
)

// BarrieredRestart retains a private exact clean cut from the actual old Result.
// It is not serializable and carries no publication/native/physical authority.
// Replay's fresh-root/workspace requirements remain completely unchanged.
type BarrieredRestart struct {
	mu                sync.Mutex
	used              bool
	config            Config
	selection         Selection
	history           [32]byte
	snapshot          storage.Snapshot
	catalog, progress []byte
	applied           record.FrameRef
	slots             uint64
	progressBytes     int64
	maxBytes          int64
}

// SuspendRestart captures the actual clean store, full journal and protected
// APPLIED/catalog while the owner excludes ALL writers and retains its roots.
// Dirty/partial results and checkpoint-history archives are unsupported.
//
// Since storage step S4a applying an effect publishes nothing, so the suspend
// makes its cut durable itself: Store.Export (payload, identity and directory
// barriers), then one catalog image of the cut and APPLIED pointing at it,
// within MaxProgressBytes. A second suspend of the same cut reuses that image;
// an image of the same name with other bytes, or without its APPLIED (an
// earlier suspend stopped between the two), refuses the suspend (Stale).
func (r *Result) SuspendRestart(ctx context.Context, source *segment.Reader, maxBytes int64) (*BarrieredRestart, error) {
	if r == nil || r.Store == nil || r.blocked || len(r.archive) != 0 || source == nil || maxBytes < 1 || maxBytes > 16<<20 || r.history.base != 0 {
		return nil, fsapi.Unavailable
	}
	h, err := readHistory(ctx, source, r.selection, r.config)
	if err != nil {
		return nil, err
	}
	if h.sum != r.history.sum {
		return nil, fsapi.Stale
	}
	if err = r.config.Authorizer.Authorize(ctx, Authorization{cloneSelection(r.selection), h.sum}); err != nil {
		return nil, err
	}
	image, err := r.Store.Export(ctx)
	if err != nil {
		return nil, fmt.Errorf("sync applied effects: %w", err)
	}
	if err = hit(ctx, r.config, EffectsDurable); err != nil {
		return nil, err
	}
	snapshot, err := r.Store.Capture(ctx, maxBytes)
	if err != nil {
		return nil, err
	}
	catalog, err := storage.EncodeImage(snapshot.Image, r.config.Storage.Limits)
	if err != nil {
		return nil, err
	}
	total := int64(8 + len(catalog))
	for _, data := range snapshot.Data {
		total += 8 + int64(len(data))
	}
	if total > maxBytes {
		return nil, fsapi.NoSpace
	}
	if err = r.publishCut(ctx, h, image); err != nil {
		return nil, err
	}
	raw, err := readFile(ctx, r.progress, "APPLIED", r.config.Storage.OwnerUID, progressSize)
	if err != nil {
		return nil, err
	}
	token := &BarrieredRestart{config: r.config, selection: cloneSelection(r.selection), history: h.sum, snapshot: snapshot, catalog: catalog, progress: raw, applied: r.Applied, slots: r.Slots, progressBytes: r.used, maxBytes: maxBytes}
	if _, err = token.readCatalog(ctx, r.progress, h); err != nil {
		return nil, err
	}
	return token, nil
}

// Reopen reconstructs a NEW store from the actual immutable protected catalog,
// verifying all payload bytes, APPLIED and complete original journal first.
// It never formats, replays, applies an effect or substitutes a saved RAM map.
func (r *BarrieredRestart) Reopen(ctx context.Context, data, journal, progress storage.Filesystem, source *segment.Reader, authorizer Authorizer) (Result, error) {
	if r == nil {
		return Result{}, fsapi.Permission
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.used || source == nil || authorizer == nil {
		return Result{}, fsapi.Permission
	}
	r.used = true
	h, err := readHistory(ctx, source, r.selection, r.config)
	if err != nil {
		return Result{}, err
	}
	if h.sum != r.history {
		return Result{}, fsapi.Stale
	}
	if err = authorizer.Authorize(ctx, Authorization{cloneSelection(r.selection), h.sum}); err != nil {
		return Result{}, err
	}
	image, err := r.readCatalog(ctx, progress, h)
	if err != nil {
		return Result{}, err
	}
	store, err := storage.Open(ctx, data, journal, r.config.Storage, image)
	if err != nil {
		return Result{}, err
	}
	actual, err := store.Capture(ctx, r.maxBytes)
	if err != nil {
		return Result{}, err
	}
	catalog, err := storage.EncodeImage(actual.Image, r.config.Storage.Limits)
	if err != nil {
		return Result{}, err
	}
	if !bytes.Equal(catalog, r.catalog) || len(actual.Data) != len(r.snapshot.Data) {
		return Result{}, fsapi.Stale
	}
	for i, body := range actual.Data {
		if !bytes.Equal(body, r.snapshot.Data[i]) {
			return Result{}, fsapi.Stale
		}
	}
	config := r.config
	config.Authorizer = authorizer
	// This one-use comparison copy no longer owns live state after the new
	// actual store and complete prefix have been verified.
	r.snapshot = storage.Snapshot{}
	r.catalog = nil
	r.progress = nil
	return Result{Store: store, Applied: r.applied, Slots: r.slots, selection: cloneSelection(r.selection), history: h, config: config, progress: progress, used: r.progressBytes}, nil
}

// publishCut publishes the image of the applied cut (index of the last
// selected effect) and APPLIED pointing at it, unless both are already
// there: a suspend of a cut that an earlier suspend published. The image
// counts against MaxProgressBytes once.
func (r *Result) publishCut(ctx context.Context, h history, image storage.Image) error {
	index := uint64(len(h.selected) - 1)
	raw, err := storage.EncodeImage(image, r.config.Storage.Limits)
	if err != nil {
		return err
	}
	name := imageName(r.config.Workspace, index)
	existing, err := readFile(ctx, r.progress, name, r.config.Storage.OwnerUID, maxImageBytes(r.config))
	switch {
	case errors.Is(err, fs.ErrNotExist):
	case errors.Is(err, fsapi.Invalid) || err == nil && len(existing) < len(raw) && bytes.HasPrefix(raw, existing):
		return errors.Join(fmt.Errorf("%w: progress image %s is unfinished or cannot be read; it stays: no APPLIED names an unfinished one, so if APPLIED does not name it, move it away and suspend again", fsapi.Stale, name), err)
	case err != nil:
		return err
	case !bytes.Equal(existing, raw):
		return fmt.Errorf("%w: a different image of this cut is already published", fsapi.Stale)
	default:
		p := progressRecord{workspace: r.config.Workspace, index: index, slots: r.Slots, source: r.Applied, prefix: h.prefixes[index], imageBytes: uint64(len(raw)), imageHash: sha256.Sum256(raw)}
		applied, aerr := readFile(ctx, r.progress, "APPLIED", r.config.Storage.OwnerUID, progressSize)
		if aerr == nil && bytes.Equal(applied, encodeProgress(p)) {
			return nil
		}
		// The image is there but APPLIED is not this cut: a suspend that
		// stopped between the two. The image is immutable and unchanged;
		// refuse rather than rewrite pointer state behind it.
		return fmt.Errorf("%w: image of this cut published without its APPLIED", fsapi.Stale)
	}
	budget := r.config.MaxProgressBytes
	if budget == 0 {
		budget = 256 << 20
	}
	if int64(len(raw))+progressSize > budget-r.used {
		return fsapi.NoSpace
	}
	written, err := publish(ctx, r.progress, r.config, r.Applied, index, r.Slots, h.prefixes[index], image)
	if err != nil {
		return err
	}
	r.used += written
	return nil
}

func (r *BarrieredRestart) readCatalog(ctx context.Context, progress storage.Filesystem, h history) (storage.Image, error) {
	raw, err := readFile(ctx, progress, "APPLIED", r.config.Storage.OwnerUID, progressSize)
	if err != nil {
		return storage.Image{}, err
	}
	if !bytes.Equal(raw, r.progress) {
		return storage.Image{}, fsapi.Stale
	}
	p, err := decodeProgress(raw)
	if err != nil {
		return storage.Image{}, err
	}
	if p.workspace != r.config.Workspace || p.index != uint64(len(h.selected)-1) || p.slots != r.slots || p.source != r.applied || p.prefix != h.prefixes[p.index] {
		return storage.Image{}, fsapi.Stale
	}
	catalog, err := readFile(ctx, progress, imageName(p.workspace, p.index), r.config.Storage.OwnerUID, maxImageBytes(r.config))
	if err != nil {
		return storage.Image{}, err
	}
	if uint64(len(catalog)) != p.imageBytes || sha256.Sum256(catalog) != p.imageHash || !bytes.Equal(catalog, r.catalog) {
		return storage.Image{}, fsapi.Stale
	}
	image, err := storage.DecodeImage(catalog, r.config.Storage.Limits)
	if err != nil {
		return storage.Image{}, err
	}
	if image.Position != r.snapshot.Image.Position || image.Volume != r.config.Storage.Volume || image.Root != r.config.Storage.Root {
		return storage.Image{}, fsapi.Stale
	}
	return image, nil
}
