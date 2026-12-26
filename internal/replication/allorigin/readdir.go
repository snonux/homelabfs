package allorigin

import (
	"context"
	"fmt"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
)

// readdir lists one fsapi page. It asks A for as many of A's pages as the
// caller's Limit needs, checks every entry, and binds continuation to the
// directory revision and A's serving generation.
func (a *Adapter) readdir(ctx context.Context, cred fsapi.Cred, c fsapi.Command) (fsapi.Result, error) {
	if err := a.readdirCommand(c); err != nil {
		return fsapi.Result{}, err
	}
	var entries []fsapi.DirEntry
	var attr *fsapi.Attr
	cookie, last := record.DirectoryPageFlag, ""
	generation := c.Generation
	for {
		if ctx.Err() != nil {
			return fsapi.Result{}, reject(fsapi.Unavailable, "READDIR deadline")
		}
		p, err := a.readdirPage(ctx, cred, c.Object, cookie)
		if err != nil {
			return fsapi.Result{}, err
		}
		page, err := a.readdirAttr(c, p, attr)
		if err != nil {
			return fsapi.Result{}, err
		}
		attr = page
		// CheckReadReply checked the UUID and the byte for each kind.
		gen := fsapi.UUID(p.Data)
		if generation.Valid() && generation != gen {
			return fsapi.Result{}, reject(fsapi.Stale, "READDIR of another serving generation")
		}
		generation = gen
		entries, cookie, last, err = takeEntries(c, p, entries, last)
		if err != nil {
			return fsapi.Result{}, err
		}
		if p.EOF || len(entries) == c.Limit {
			return fsapi.Result{Entries: entries, DirectoryRevision: attr.Revision, Generation: generation, Attr: attr}, nil
		}
	}
}

func (a *Adapter) readdirCommand(c fsapi.Command) error {
	switch {
	case a.cfg.Launch.Node == a.cfg.Authority.Sequencer.Node:
		return reject(fsapi.Unsupported, "A reads its own committed view; only non-owner reads are routed")
	case c.Mount != a.cfg.Volume:
		return reject(fsapi.Invalid, "read for another mount")
	case c.Required != (fsapi.Position{}) || c.Handle != 0:
		return reject(fsapi.Unsupported, "routed reads take no handle or required source cut")
	case c.Object.Home != a.cfg.Volume:
		return reject(fsapi.Unsupported, "an object of another volume")
	case c.Limit < 1 || c.Limit > maxPage:
		return reject(fsapi.Invalid, "READDIR limit")
	case len(c.After) > 255:
		return reject(fsapi.Invalid, "READDIR cursor")
	case c.After != "" && c.DirectoryRevision == 0:
		return reject(fsapi.Invalid, "READDIR continuation without a revision")
	case c.DirectoryRevision != 0 && !c.Generation.Valid():
		return reject(fsapi.Stale, "READDIR continuation without a generation")
	}
	return nil
}

func (a *Adapter) readdirPage(ctx context.Context, cred fsapi.Cred, object fsapi.ObjectID, cookie uint64) (record.ReadReply, error) {
	q := record.ReadRequest{Volume: a.cfg.Volume, View: a.cfg.View, Object: object, Kind: readReaddir, Cookie: cookie, Credentials: credentials(cred)}
	return a.route(ctx, q)
}

func (a *Adapter) readdirAttr(c fsapi.Command, p record.ReadReply, seen *fsapi.Attr) (*fsapi.Attr, error) {
	switch {
	case int(p.Code) >= len(fsapi.Errnos()):
		return nil, reject(fsapi.Unavailable, fmt.Sprintf("reply code %d is no fsapi.Errno", p.Code))
	case p.Code != 0:
		return nil, fmt.Errorf("%s: A refused the read: %w", errPrefix, fsapi.Errno(p.Code))
	case p.Attr == nil || p.Attr.Type != uint8(fsapi.Directory) || p.Attr.Revision == 0:
		return nil, reject(fsapi.Unavailable, "READDIR reply without the directory")
	}
	attr := attr(c.Object, *p.Attr)
	if err := attr.Validate(); err != nil {
		return nil, reject(fsapi.Unavailable, "READDIR directory attributes")
	}
	if c.DirectoryRevision != 0 && attr.Revision != c.DirectoryRevision || seen != nil && attr.Revision != seen.Revision {
		return nil, reject(fsapi.Stale, "directory changed during READDIR")
	}
	return attr, nil
}

// takeEntries appends the names after After, up to Limit, and returns the
// cookie of A's last entry on this page.
func takeEntries(c fsapi.Command, p record.ReadReply, entries []fsapi.DirEntry, prev string) ([]fsapi.DirEntry, uint64, string, error) {
	cookie := uint64(0)
	for i, e := range p.Entries {
		if err := checkEntry(c, e, prev); err != nil {
			return nil, 0, "", err
		}
		prev, cookie = e.Name, e.Cookie
		if e.Name > c.After && len(entries) < c.Limit {
			kind := fsapi.Kind(p.Data[len(fsapi.UUID{})+i])
			entries = append(entries, fsapi.DirEntry{Name: e.Name, Object: e.Object, Revision: e.EntryRevision, Kind: kind})
		}
	}
	if !p.EOF && (len(p.Entries) == 0 || cookie == 0) {
		return nil, 0, "", reject(fsapi.Unavailable, "READDIR page that does not advance")
	}
	return entries, cookie, prev, nil
}

func checkEntry(c fsapi.Command, e record.ReadEntry, prev string) error {
	switch {
	case e.Name <= prev && prev != "":
		return reject(fsapi.Unavailable, "READDIR names out of order")
	case e.EntryRevision == 0:
		return reject(fsapi.Unavailable, "READDIR entry without revision")
	case !e.Object.Valid() || e.Object.Home != c.Mount:
		return reject(fsapi.Unavailable, "READDIR entry of another volume")
	}
	return nil
}
