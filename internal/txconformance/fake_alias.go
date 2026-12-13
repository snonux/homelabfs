package txconformance

import (
	"slices"

	"git.buetow.org/homelabfs/internal/fsapi"
)

// fakeAliases serves ordinary operations; each volume is one mount whose
// cache serves reads and mappings until a write invalidates it.
type fakeAliases struct{ f *Fake }

var codeErrno = map[fsapi.TransactionCode]fsapi.Errno{
	fsapi.MissingObject: fsapi.NotFound, fsapi.InvalidInput: fsapi.Invalid, fsapi.AccessDenied: fsapi.Permission,
}

// lookup resolves p with search checks. The caller holds f.mu.
func (a fakeAliases) lookup(p VolumePath, cred fsapi.Cred) (*fakeObject, *fakeObject, string, error) {
	f := a.f
	if f.down {
		return nil, nil, "", fsapi.Unavailable
	}
	parent, name, code := f.parentOf(p.Volume, splitPath(p.Path), &cred)
	if code != fsapi.NoFailure {
		return nil, nil, "", codeErrno[code]
	}
	o, ok := f.objects[parent.entries[name]]
	if !ok {
		return nil, nil, "", fsapi.NotFound
	}
	return o, parent, name, nil
}

func (a fakeAliases) regular(p VolumePath, cred fsapi.Cred, bits uint16) (*fakeObject, error) {
	o, _, _, err := a.lookup(p, cred)
	switch {
	case err != nil:
		return nil, err
	case o.kind != fsapi.Regular:
		return nil, fsapi.IsDirectory
	case !allowed(o, cred, bits):
		return nil, fsapi.Permission
	}
	return o, nil
}

// cached reads o through mount's cache, filling it on a miss.
func (f *Fake) cached(mount fsapi.UUID, o *fakeObject) []byte {
	cache := f.caches[mount]
	data, ok := cache[o.id]
	if !ok {
		data = slices.Clone(o.data)
		cache[o.id] = data
	}
	return slices.Clone(data)
}

func (a fakeAliases) Read(p VolumePath, cred fsapi.Cred) ([]byte, error) {
	a.f.mu.Lock()
	defer a.f.mu.Unlock()
	o, err := a.regular(p, cred, 4)
	if err != nil {
		return nil, err
	}
	return a.f.cached(p.Volume, o), nil
}

// Write replaces the home object's bytes and invalidates every other mount.
func (a fakeAliases) Write(p VolumePath, data []byte, cred fsapi.Cred) error {
	a.f.mu.Lock()
	defer a.f.mu.Unlock()
	o, err := a.regular(p, cred, 2)
	if err != nil {
		return err
	}
	o.data, o.revision = slices.Clone(data), o.revision+1
	for mount, cache := range a.f.caches {
		if mount == p.Volume {
			cache[o.id] = slices.Clone(data)
		} else if a.f.bugs&BugNoAliasInvalidation == 0 {
			delete(cache, o.id)
		}
	}
	return nil
}

func (a fakeAliases) Chmod(p VolumePath, mode uint16, cred fsapi.Cred) error {
	a.f.mu.Lock()
	defer a.f.mu.Unlock()
	o, _, _, err := a.lookup(p, cred)
	if err != nil {
		return err
	}
	if cred.UID != 0 && cred.UID != o.uid {
		return fsapi.Permission
	}
	o.mode, o.revision = mode&0o7777, o.revision+1
	return nil
}

func (a fakeAliases) Unlink(p VolumePath, cred fsapi.Cred) error {
	a.f.mu.Lock()
	defer a.f.mu.Unlock()
	o, parent, name, err := a.lookup(p, cred)
	switch {
	case err != nil:
		return err
	case o.kind == fsapi.Directory:
		return fsapi.IsDirectory
	case !allowed(parent, cred, 3):
		return fsapi.Permission
	}
	delete(parent.entries, name)
	parent.revision++
	a.f.unlinkObject(o.id)
	return nil
}

func (a fakeAliases) Lock(p VolumePath, owner uint64) error {
	a.f.mu.Lock()
	defer a.f.mu.Unlock()
	o, _, _, err := a.lookup(p, fsapi.Cred{UID: 0})
	if err != nil {
		return err
	}
	if holder, ok := a.f.locks[o.id]; ok && holder != owner {
		return fsapi.WouldBlock
	}
	a.f.locks[o.id] = owner
	return nil
}

func (a fakeAliases) Unlock(p VolumePath, owner uint64) error {
	a.f.mu.Lock()
	defer a.f.mu.Unlock()
	o, _, _, err := a.lookup(p, fsapi.Cred{UID: 0})
	if err != nil {
		return err
	}
	if holder, ok := a.f.locks[o.id]; !ok || holder != owner {
		return fsapi.Invalid
	}
	delete(a.f.locks, o.id)
	return nil
}

func (a fakeAliases) open(p VolumePath, cred fsapi.Cred, mapped bool) (Handle, error) {
	a.f.mu.Lock()
	defer a.f.mu.Unlock()
	o, err := a.regular(p, cred, 4)
	if err != nil {
		return 0, err
	}
	a.f.nextHandle++
	a.f.handles[a.f.nextHandle] = &fakeHandle{object: o.id, mount: p.Volume, mapped: mapped}
	return a.f.nextHandle, nil
}

func (a fakeAliases) Open(p VolumePath, cred fsapi.Cred) (Handle, error) {
	return a.open(p, cred, false)
}

func (a fakeAliases) Map(p VolumePath, cred fsapi.Cred) (Handle, error) { return a.open(p, cred, true) }

// ReadHandle reads an open handle directly, or a mapping through its mount's
// page cache. Handles stay bound to their object across rename and unlink.
func (a fakeAliases) ReadHandle(h Handle) ([]byte, error) {
	a.f.mu.Lock()
	defer a.f.mu.Unlock()
	handle, ok := a.f.handles[h]
	if !ok {
		return nil, fsapi.Stale
	}
	o, ok := a.f.objects[handle.object]
	if !ok {
		return nil, fsapi.Stale
	}
	if handle.mapped {
		return a.f.cached(handle.mount, o), nil
	}
	return slices.Clone(o.data), nil
}

func (a fakeAliases) Close(h Handle) error {
	a.f.mu.Lock()
	defer a.f.mu.Unlock()
	handle, ok := a.f.handles[h]
	if !ok {
		return fsapi.Stale
	}
	delete(a.f.handles, h)
	if o, ok := a.f.objects[handle.object]; ok {
		a.f.reclaim(o)
	}
	return nil
}
