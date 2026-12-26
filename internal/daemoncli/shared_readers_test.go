package daemoncli

import (
	"testing"

	"git.buetow.org/homelabfs/internal/csirecord"
)

func TestCSISharedReaderProvision(t *testing.T) {
	r := newCSIRig(t)
	r.claims = csirecord.NewMemoryClaims(csiTestCluster)
	r.file.SharedReaders = true
	r.readOnlyView(true)
	r.init()
	_, stop := startNFSServe(t, r.config)
	if _, err := r.claim(r.confirmed()...); err != nil {
		t.Fatal(err)
	}
	st := r.stageReader()
	c, err := r.claim(r.confirmed()...)
	if err != nil || c.Readers != 1 || c.Worker != r.file.Worker || c.Stage != st.Stage {
		t.Fatalf("claim %+v %v", c, err)
	}
	if got := r.onRoot(procMkdir, mkdirArgs("new")); got != nfs3StatusROFS {
		t.Fatalf("mkdir: %d", got)
	}
	r.unstage(st.Stage)
	if err := stop(); err != nil {
		t.Fatal(err)
	}
}

func TestCSISharedReaderConfiguration(t *testing.T) {
	f := csiFile{SharedReaders: true, ReadOnly: true}
	if checkCSIViews(Config{}, f) != nil || csiExport(f) == csiExport(csiFile{ReadOnly: true}) {
		t.Fatal("sharing missing from export identity")
	}
	for _, bad := range []csiFile{
		{SharedReaders: true},
		{SharedReaders: true, ReadOnly: true, GuestVM: "guest"},
		{SharedReaders: true, ReadOnly: true, Views: []csiView{{View: "writer", Port: 30111}}},
	} {
		if checkCSIViews(Config{}, bad) == nil {
			t.Fatalf("accepted %+v", bad)
		}
	}
}
