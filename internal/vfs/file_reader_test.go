package vfs

import (
	"context"
	"errors"
	"io"
	"os"
	"strings"
	"testing"
	"testing/iotest"
)

func TestAFileReaderHasExactlyItsBytes(t *testing.T) {
	d, err := NewSimulator(Config{})
	if err != nil {
		t.Fatal(err)
	}
	f, err := d.Open(t.Context(), "a", os.O_RDWR|os.O_CREATE, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	const all = "all of it"
	if _, err := f.WriteAt(t.Context(), []byte(all), 0); err != nil {
		t.Fatal(err)
	}
	for size := range int64(len(all) + 1) {
		if err := iotest.TestReader(NewFileReader(t.Context(), f, size), []byte(all[:size])); err != nil {
			t.Errorf("%d bytes: %v", size, err)
		}
	}
	var got strings.Builder
	if _, err := io.Copy(&got, NewFileReader(t.Context(), f, int64(len(all))+1)); !errors.Is(err, io.ErrUnexpectedEOF) || got.String() != all {
		t.Errorf("longer than the file: %q, %v", got.String(), err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := NewFileReader(ctx, f, 3).Read(make([]byte, 1)); !errors.Is(err, context.Canceled) {
		t.Error(err)
	}
}
