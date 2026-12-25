package fsservice

import (
	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/storage"
)

// payloadUse counts what the payload files take on the disk, by the frames of the journal (task
// gl5; docs/spec/Durability/05-full-dataset.md, "The reserve"). The size of a file alone does not tell it: ZFS
// keeps the one record of a file that was cut as large as it ever was. The start counts from the
// journal and the service as it appends, so both have one number.
type payloadUse struct {
	files     map[fsapi.ObjectID]payloadFile
	now, peak int64 // peak is the most at once
}

type payloadFile struct{ size, most, disk int64 }

func (u *payloadUse) see(payload any) {
	switch p := payload.(type) {
	case record.Mutation:
		for _, o := range p.Redo.Objects {
			if fsapi.Kind(o.After.Type) == fsapi.Directory {
				continue
			}
			f := u.files[o.Object]
			f.size = int64(o.After.Size)
			f.most = max(f.most, f.size)
			u.put(o.Object, f)
		}
	case record.Reclaim:
		u.now -= u.files[p.Object].disk
		delete(u.files, p.Object)
	}
}

func (u *payloadUse) put(id fsapi.ObjectID, f payloadFile) {
	if u.files == nil {
		u.files = map[fsapi.ObjectID]payloadFile{}
	}
	u.now -= f.disk
	f.disk = storage.PayloadKept(f.size, f.most)
	u.now += f.disk
	u.peak = max(u.peak, u.now)
	u.files[id] = f
}

// grows is by how much the file takes more, or less, with another size. A volume whose journal
// was trimmed may not know how large the file was once.
func (u *payloadUse) grows(id fsapi.ObjectID, old, size int64) int64 {
	most := max(u.files[id].most, old)
	return storage.PayloadKept(size, max(most, size)) - storage.PayloadKept(old, most)
}
