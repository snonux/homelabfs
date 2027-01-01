package keepstore

import (
	"crypto/sha256"
	"testing"

	"git.buetow.org/homelabfs/internal/storage"
	"git.buetow.org/homelabfs/internal/vfs"
)

// The images of a volume whose files end with their last name say so, on the disk too, and come back with the mark. A start
// whose digests are those of the images without it is another one.
func TestStartsKeepTheMarkOfTheirImages(t *testing.T) {
	marks := func(p *proven) {
		for i := range p.images {
			p.images[i].Image.NamelessEnd = true
			raw, err := storage.EncodeMarked(p.images[i].Image, storage.Limits{})
			if err != nil {
				t.Fatal(err)
			}
			p.Checkpoint.Mixed.Start.Images[i].SHA256 = sha256.Sum256(raw)
		}
	}
	d, marked, plain := disk(t, 1, vfs.Lose), provenAt(t, 1, 4, nil, marks), provenAt(t, 1, 4, nil)
	s := openStarts(t, d, StartLimits{})
	if err := s.Keep(t.Context(), plain.Start, marked.images); err == nil {
		t.Fatal("marked images are kept for a start that names them without the mark")
	}
	if err := s.Keep(t.Context(), marked.Start, plain.images); err == nil {
		t.Fatal("images without the mark are kept for a start that names it")
	}
	keepAll(t, s, marked)
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	s = openStarts(t, d, StartLimits{})
	got, images, ok, err := s.Load(t.Context())
	if err != nil || !ok || got.Digest != marked.Digest || len(images) != 2 {
		t.Fatal(ok, err)
	}
	for _, x := range images {
		if !x.Image.NamelessEnd {
			t.Error("the mark is gone")
		}
	}
}
