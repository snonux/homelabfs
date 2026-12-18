package index

import "git.buetow.org/homelabfs/internal/fsapi"

// Value codecs of layout V2. Each Encode is total; each Decode refuses (with
// ErrCorrupt) a short value, trailing bytes, a flag other than 0 or 1 and a
// length or count past the end, so Encode(Decode(v)) == v for every value
// Decode accepts. The CRC32C is added and checked by the index (seal), not
// here. The codecs check structure only; the catalog rules stay storage's.

func (e *enc) descriptor(d Descriptor) {
	e.id(d.Object)
	e.u8(uint8(d.Kind))
	e.uuid(d.Creation)
}

func (d *dec) descriptor() Descriptor {
	return Descriptor{Object: d.id(), Kind: fsapi.Kind(d.u8()), Creation: d.uuid()}
}

func (e *enc) attr(a fsapi.Attr) {
	e.id(a.Object)
	e.u8(uint8(a.Kind))
	e.u32(a.UID)
	e.u32(a.GID)
	e.u16(a.Mode)
	e.i64(a.Size)
	e.u64(a.Nlink)
	e.u64(a.Revision)
	e.ts(a.Atime)
	e.ts(a.Mtime)
	e.ts(a.Ctime)
}

func (d *dec) attr() fsapi.Attr {
	a := fsapi.Attr{Object: d.id(), Kind: fsapi.Kind(d.u8()), UID: d.u32(), GID: d.u32(), Mode: d.u16()}
	a.Size, a.Nlink, a.Revision = d.i64(), d.u64(), d.u64()
	a.Atime, a.Mtime, a.Ctime = d.ts(), d.ts(), d.ts()
	return a
}

// referenceSize is the smallest encoded Reference: ID, name length, revision.
const referenceSize = 32 + 4 + 8

// EncodeObject encodes the value of Objects.
func EncodeObject(o ObjectRecord) []byte {
	e := &enc{}
	e.descriptor(o.Descriptor)
	e.attr(o.Attr)
	e.bytes(o.Text)
	e.u64(o.LedgerRevision)
	e.u32(uint32(len(o.References)))
	for _, r := range o.References {
		e.id(r.Parent)
		e.bytes([]byte(r.Name))
		e.u64(r.Revision)
	}
	e.flag(o.Parent != nil)
	if o.Parent != nil {
		e.u64(o.Parent.Revision)
		e.id(o.Parent.Object)
		e.u64(o.Parent.EntryRevision)
	}
	return e.b
}

// DecodeObject decodes the value of Objects. Empty Text and References
// decode as nil.
func DecodeObject(v []byte) (ObjectRecord, error) {
	d := &dec{b: v}
	o := ObjectRecord{Descriptor: d.descriptor(), Attr: d.attr()}
	if o.Text = d.bytes(); len(o.Text) == 0 {
		o.Text = nil
	}
	o.LedgerRevision = d.u64()
	n := d.count(referenceSize)
	for range n {
		o.References = append(o.References, Reference{Parent: d.id(), Name: string(d.bytes()), Revision: d.u64()})
	}
	if d.flag() {
		o.Parent = &Parent{Revision: d.u64(), Object: d.id(), EntryRevision: d.u64()}
	}
	if err := d.done(); err != nil {
		return ObjectRecord{}, err
	}
	return o, nil
}

// EncodeEntry encodes the value of Entries.
func EncodeEntry(r EntryRecord) []byte {
	e := &enc{}
	e.u64(r.Revision)
	e.id(r.Target)
	return e.b
}

// DecodeEntry decodes the value of Entries.
func DecodeEntry(v []byte) (EntryRecord, error) {
	d := &dec{b: v}
	r := EntryRecord{Revision: d.u64(), Target: d.id()}
	return r, d.done()
}

// EncodeRevision encodes the value of Tombs.
func EncodeRevision(revision uint64) []byte { return SlotKey(revision) }

// DecodeRevision decodes the value of Tombs.
func DecodeRevision(v []byte) (uint64, error) { return ParseSlot(v) }

func (e *enc) frameRef(f FrameRef) {
	e.u8(f.StreamKind)
	e.u8(boolByte(f.Reporter != nil) | boolByte(f.ReporterIncarnation != nil)<<1)
	if f.Reporter != nil {
		e.uuid(*f.Reporter)
	}
	if f.ReporterIncarnation != nil {
		e.uuid(*f.ReporterIncarnation)
	}
	e.position(f.Position)
	e.hash(f.SHA256)
}

func (d *dec) frameRef() FrameRef {
	f := FrameRef{StreamKind: d.u8()}
	flags := d.u8()
	if flags > 3 {
		d.fail("frame reference flags %#x", flags)
	}
	if flags&1 != 0 {
		u := d.uuid()
		f.Reporter = &u
	}
	if flags&2 != 0 {
		u := d.uuid()
		f.ReporterIncarnation = &u
	}
	f.Position, f.SHA256 = d.position(), d.hash()
	return f
}

// EncodePin encodes the value of Pins.
func EncodePin(p PinRecord) []byte {
	e := &enc{}
	e.id(p.Object)
	e.uuid(p.Generation)
	e.uuid(p.Incarnation)
	e.flag(p.Active)
	e.flag(p.Release != nil)
	if p.Release != nil {
		e.frameRef(*p.Release)
	}
	return e.b
}

// DecodePin decodes the value of Pins. An active pin with a release frame
// is refused: the reference is set only when the pin is released.
func DecodePin(v []byte) (PinRecord, error) {
	d := &dec{b: v}
	p := PinRecord{Object: d.id(), Generation: d.uuid(), Incarnation: d.uuid(), Active: d.flag()}
	if d.flag() {
		f := d.frameRef()
		p.Release = &f
	}
	if p.Active && p.Release != nil {
		d.fail("active pin with a release frame")
	}
	if err := d.done(); err != nil {
		return PinRecord{}, err
	}
	return p, nil
}

// EncodeDescriptor encodes the value of Retired.
func EncodeDescriptor(r Descriptor) []byte {
	e := &enc{}
	e.descriptor(r)
	return e.b
}

// DecodeDescriptor decodes the value of Retired.
func DecodeDescriptor(v []byte) (Descriptor, error) {
	d := &dec{b: v}
	r := d.descriptor()
	return r, d.done()
}

// EncodeReceipt encodes the value of Receipts.
func EncodeReceipt(r ReceiptRecord) []byte {
	e := &enc{}
	e.uuid(r.ID)
	e.hash(r.SHA256)
	return e.b
}

// DecodeReceipt decodes the value of Receipts.
func DecodeReceipt(v []byte) (ReceiptRecord, error) {
	d := &dec{b: v}
	r := ReceiptRecord{ID: d.uuid(), SHA256: d.hash()}
	return r, d.done()
}

// DecodeEmpty checks the value of PinsByObject and Orphans: empty.
func DecodeEmpty(v []byte) error {
	d := &dec{b: v}
	return d.done()
}
