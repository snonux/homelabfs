package normalnode

import (
	"errors"
	"reflect"
	"slices"
	"testing"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/sim"
)

func intentCommands() map[string]fsapi.Command {
	id := func(s string) fsapi.ObjectID {
		return fsapi.ObjectID{Home: sim.UUID(1, "v"), Allocation: sim.UUID(1, s)}
	}
	mode, uid, gid := uint16(0o640), uint32(1), uint32(2)
	return map[string]fsapi.Command{
		"unlink":   {Operation: fsapi.Unlink, Mount: sim.UUID(1, "v"), Parent: id("parent"), Name: "name"},
		"rmdir":    {Operation: fsapi.Rmdir, Mount: sim.UUID(1, "v"), Parent: id("parent"), Name: "name"},
		"rename":   {Operation: fsapi.RenameOp, Mount: sim.UUID(1, "v"), Parent: id("parent"), Name: "name", Destination: id("other"), DestinationMount: sim.UUID(1, "v"), NewName: "new", NoReplace: true},
		"mkdir":    {Operation: fsapi.Mkdir, Mount: sim.UUID(1, "v"), Parent: id("parent"), Name: "name", Mode: 0o750, Umask: 0o022},
		"symlink":  {Operation: fsapi.SymlinkOp, Mount: sim.UUID(1, "v"), Parent: id("parent"), Name: "name", Data: []byte("text")},
		"link":     {Operation: fsapi.LinkOp, Mount: sim.UUID(1, "v"), Object: id("object"), Destination: id("parent"), DestinationMount: sim.UUID(1, "v"), NewName: "name"},
		"truncate": {Operation: fsapi.Truncate, Mount: sim.UUID(1, "v"), Object: id("object"), Size: 7},
		"chmod":    {Operation: fsapi.Setattr, Mount: sim.UUID(1, "v"), Object: id("object"), Attributes: fsapi.Attributes{Mode: &mode}},
		"setattr": {Operation: fsapi.Setattr, Mount: sim.UUID(1, "v"), Object: id("object"), Attributes: fsapi.Attributes{Mode: &mode, UID: &uid, GID: &gid,
			Atime: &fsapi.Timestamp{Seconds: -3}, Mtime: &fsapi.Timestamp{Seconds: 4, Nanoseconds: 5}}},
		"create": {Operation: fsapi.Create, Mount: sim.UUID(1, "v"), Parent: id("parent"), Name: "name", Mode: 0o640, Umask: 0o022, Flags: clientFlags},
		"write":  {Operation: fsapi.Write, Mount: sim.UUID(1, "v"), Object: id("object"), Offset: 7, Data: []byte("data")},
	}
}

// What O sends is what A plans.
func TestIntentRoundTrip(t *testing.T) {
	allocation := fsapi.ObjectID{Home: sim.UUID(1, "v"), Allocation: sim.UUID(1, "new")}
	for name, c := range intentCommands() {
		intent, err := intentOf(c, allocation, nil)
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		back, object, err := commandOf(intent, c.Mount)
		if err != nil || !reflect.DeepEqual(back, c) || (object == allocation) != creates(c.Operation) {
			t.Fatalf("%s: back as %+v, %v, %v", name, back, object, err)
		}
	}
}

// A RENAME names both objects that O saw, says so if they are one, and never drops the
// flag. An UNLINK and an RMDIR name what goes away.
func TestIntentNamesWhatOSaw(t *testing.T) {
	object, other := fsapi.ObjectID{Home: sim.UUID(1, "v"), Allocation: sim.UUID(1, "x")}, fsapi.ObjectID{Home: sim.UUID(1, "v"), Allocation: sim.UUID(1, "y")}
	of := func(name string, replaced *fsapi.ObjectID, noReplace bool) any {
		c := intentCommands()[name]
		c.NoReplace = noReplace
		intent, err := intentOf(c, object, replaced)
		if err != nil {
			t.Fatal(err)
		}
		return intent.Arguments
	}
	if of("unlink", nil, false).(record.Unlink).Removed != object || of("rmdir", nil, false).(record.Rmdir).Removed != object {
		t.Fatal("what is removed")
	}
	if a := of("rename", nil, true).(record.Rename); a.Source != object || a.Replaced != nil || a.Noop || a.Policy != renameNoReplace {
		t.Fatalf("free name: %+v", a)
	}
	if a := of("rename", &other, false).(record.Rename); a.Source != object || *a.Replaced != other || a.Noop || a.Policy != renameReplace {
		t.Fatalf("another object: %+v", a)
	}
	if a := of("rename", &object, false).(record.Rename); *a.Replaced != object || !a.Noop {
		t.Fatalf("the same object: %+v", a)
	}
}

// Every field of a command is either in the intent or refused when it is set:
// a field that fsapi gets later is refused by the same rule.
func TestIntentDropsNoField(t *testing.T) {
	for name, c := range intentCommands() {
		plain, err := intentOf(c, fsapi.ObjectID{}, nil)
		if err != nil {
			t.Fatal(err)
		}
		for i := range reflect.TypeFor[fsapi.Command]().NumField() {
			changed := c.Clone()
			field := reflect.ValueOf(&changed).Elem().Field(i)
			if !perturb(field) {
				t.Fatalf("no other value for %s", reflect.TypeFor[fsapi.Command]().Field(i).Name)
			}
			intent, err := intentOf(changed, fsapi.ObjectID{}, nil)
			// The volume is the document's, not the intent's; the operation chooses it.
			switch f := reflect.TypeFor[fsapi.Command]().Field(i).Name; {
			case f == "Mount" || f == "Operation" || err != nil:
			case reflect.DeepEqual(intent, plain):
				t.Errorf("%s: field %s is dropped in silence", name, f)
			}
		}
	}
}

// A CREATE that brings its times (the NFS front end's verifier) has no form in an intent of O:
// refused, so that no file is made without them.
func TestIntentRefusesACreateWithTimes(t *testing.T) {
	for _, set := range []func(*fsapi.Attributes){
		func(a *fsapi.Attributes) { a.Atime = &fsapi.Timestamp{Seconds: 1} },
		func(a *fsapi.Attributes) { a.Mtime = &fsapi.Timestamp{Seconds: 1} },
	} {
		c := intentCommands()["create"]
		set(&c.Attributes)
		if _, err := intentOf(c, fsapi.ObjectID{}, nil); err == nil {
			t.Error("the times are dropped in silence")
		}
	}
}

// perturb changes the first settable scalar in v.
func perturb(v reflect.Value) bool {
	switch v.Kind() {
	case reflect.Bool:
		v.SetBool(!v.Bool())
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64:
		v.SetInt(v.Int() + 1)
	case reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64:
		v.SetUint(v.Uint() + 1)
	case reflect.String:
		v.SetString(v.String() + "x")
	case reflect.Slice:
		v.Set(reflect.Append(v, reflect.Zero(v.Type().Elem())))
	case reflect.Pointer:
		v.Set(reflect.New(v.Type().Elem()))
	case reflect.Array:
		return perturb(v.Index(0))
	case reflect.Struct:
		for i := range v.NumField() {
			if v.Field(i).CanSet() && perturb(v.Field(i)) {
				return true
			}
		}
		return false
	default:
		return false
	}
	return true
}

// A refuses every REQUEST outside the path before it plans anything.
func TestPlanningRefuses(t *testing.T) {
	volume, view := sim.UUID(1, "v"), sim.UUID(1, "view")
	intent, err := intentOf(intentCommands()["write"], fsapi.ObjectID{}, nil)
	if err != nil {
		t.Fatal(err)
	}
	good := func() record.Request {
		return record.Request{Credentials: record.Credentials{UID: 1, GID: 2, Groups: []uint32{3}}, Document: record.RequestDocument{Class: 2, Internal: &record.InternalRequest{NamespaceVolume: volume, View: view, Intent: intent}}}
	}
	p, err := planningOf(good(), volume, view)
	if err != nil || p.Cred.UID != 1 || p.Cred.GID != 2 || !slices.Equal(p.Cred.Groups, []uint32{3}) || string(p.Command.Data) != "data" {
		t.Fatalf("planning %+v, %v", p, err)
	}
	for name, edit := range map[string]func(*record.Request){
		"class":             func(q *record.Request) { q.Document.Class = 1 },
		"no document":       func(q *record.Request) { q.Document.Internal = nil },
		"volume":            func(q *record.Request) { q.Document.Internal.NamespaceVolume = view },
		"view":              func(q *record.Request) { q.Document.Internal.View = volume },
		"kind":              func(q *record.Request) { q.Document.Internal.Intent.Kind = intentCreate },
		"selected metadata": func(q *record.Request) { q.Document.Internal.Intent.SelectedMetadata = make([]record.ObjectEdit, 1) },
		"shared create": func(q *record.Request) {
			q.Document.Internal.Intent = record.Intent{Kind: intentCreate, Arguments: record.Create{Name: "n"}}
		},
		"huge size": func(q *record.Request) {
			q.Document.Internal.Intent = record.Intent{Kind: intentTruncate, Arguments: record.Truncate{Size: 1 << 63}}
		},
		"setattr with now": func(q *record.Request) {
			q.Document.Internal.Intent = record.Intent{Kind: intentSetattr, Arguments: record.Setattr{Mask: maskMtime, Mtime: &record.TimeSelection{Source: 2}}}
		},
		"unlink as rmdir": func(q *record.Request) {
			q.Document.Internal.Intent = record.Intent{Kind: intentRmdir, Arguments: record.Unlink{Name: "n"}}
		},
		"rmdir as unlink": func(q *record.Request) {
			q.Document.Internal.Intent = record.Intent{Kind: intentUnlink, Arguments: record.Rmdir{Name: "n"}}
		},
		"rename without a policy": func(q *record.Request) {
			q.Document.Internal.Intent = record.Intent{Kind: intentRename, Arguments: record.Rename{SourceName: "n", DestinationName: "m"}}
		},
		"rename with another policy": func(q *record.Request) {
			q.Document.Internal.Intent = record.Intent{Kind: intentRename, Arguments: record.Rename{SourceName: "n", DestinationName: "m", Policy: 3}}
		},
		"huge offset": func(q *record.Request) {
			q.Document.Internal.Intent = record.Intent{Kind: intentWrite, Arguments: record.Write{Offset: 1 << 63}}
		},
	} {
		q := good()
		edit(&q)
		if _, err := planningOf(q, volume, view); err == nil {
			t.Errorf("%s: planned", name)
		}
	}
}

// No wire code becomes a success, and an errno keeps its meaning.
func TestClientErrors(t *testing.T) {
	if errnoOf(uint16(fsapi.Exists)) != fsapi.Exists || errnoOf(0) != fsapi.Unavailable || errnoOf(60000) != fsapi.Unavailable {
		t.Fatal("wire codes")
	}
	if failed(errors.New("x")).Code != fsapi.Unavailable || failed(fsapi.OK).Code != fsapi.Unavailable || failed(fsapi.NotFound).Code != fsapi.NotFound {
		t.Fatal("errors before an effect")
	}
	w := wireCredentials(fsapi.Cred{UID: 1, GID: 2, Groups: []uint32{9, 3, 9}})
	if !slices.Equal(w.Groups, []uint32{3, 9}) {
		t.Fatalf("groups %v", w.Groups)
	}
}
