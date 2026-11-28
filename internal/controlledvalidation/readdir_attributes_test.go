package controlledvalidation

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"sort"
	"strings"
	"testing"

	"github.com/snonux/homelabfs/internal/fsapi"
	"github.com/snonux/homelabfs/internal/fsservice"
	"github.com/snonux/homelabfs/internal/guestbridge"
)

// seedT1Directory recreates zq3 T1's leaf contents (zp4, R26-1) through real
// serialized planning: two regular files and the setgid and sticky
// directories, the four names claim #166's READDIR page listed in zq3-r26.
func seedT1Directory(h *allocationHarness) {
	h.f.t.Helper()
	seeds := []struct {
		name string
		dir  bool
		mode uint16
	}{{"group", false, 0750}, {"group-tail", false, 0640}, {"setgid", true, 02777}, {"sticky", true, 01777}}
	for _, seed := range seeds {
		operation, err := newUUID()
		mustAllocation(h.f.t, err)
		allocation, err := newUUID()
		mustAllocation(h.f.t, err)
		c := createCommand(h.f, seed.name)
		c.Mode = seed.mode
		if seed.dir {
			c.Operation = fsapi.Mkdir
			c.Flags = fsapi.OpenFlags{}
		}
		err = h.f.service.Controlled(h.f.t.Context(), *h.f.config.Validation, func(ctx context.Context, cut *fsservice.ControlledCut) error {
			plan, err := cut.PlanControlled(ctx, fsapi.Cred{UID: 1000, GID: 1001, Groups: []uint32{200}}, c, operation, fsapi.ObjectID{Home: id(1), Allocation: allocation}, nil)
			if err != nil {
				return err
			}
			result, err := cut.ApplyControlled(ctx, plan, false)
			if err == nil && result.Code != fsapi.OK {
				return result.Code
			}
			return err
		})
		mustAllocation(h.f.t, err)
	}
}

// guestAttrFields is the exact field set the guest's hfs_attr_decode accepts
// (patch 0002); any other shape, null included, is -EPROTO.
const guestAttrFields = "atime,ctime,gid,kind,mode,mtime,nlink,object_allocation,object_home,revision,size,uid"

func attrFields(t *testing.T, raw json.RawMessage) map[string]json.RawMessage {
	t.Helper()
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(raw, &fields); err != nil || fields == nil {
		t.Fatalf("attributes %s are not an object, the guest rejects the page (-EPROTO)", raw)
	}
	keys := make([]string, 0, len(fields))
	for k := range fields {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	if got := strings.Join(keys, ","); got != guestAttrFields {
		t.Fatalf("attribute fields %s, guest requires %s", got, guestAttrFields)
	}
	return fields
}

// TestReaddirPageCarriesDirectoryAttributes pins zp4 (R26-1): the guest's
// hfs_iterate decodes the page's top-level attributes as the listed
// directory's (kind DIRECTORY, the READDIR object's identity, a nonzero
// revision that becomes the cursor revision) before it publishes any entry.
// zq3-r26 claim #166 carried "attributes":null, so m0 blocked the session as a
// "malformed READDIR page" (-71) and the listing failed EACCES.
func TestReaddirPageCarriesDirectoryAttributes(t *testing.T) {
	h := newAllocationHarnessProtocol(t, guestbridge.CleanupProtocol())
	seedT1Directory(h)
	root := cleanupRoot(h)
	call := cleanupCall(h, "READDIR", map[string]any{"object": root, "after": "", "revision": 0, "limit": 256})
	e, _ := h.stored(call)
	var page struct {
		Code       string
		Attributes json.RawMessage
		Entries    []struct {
			Name       string
			Attributes json.RawMessage
		}
	}
	mustAllocation(t, json.Unmarshal(e.Result, &page))
	if page.Code != "OK" {
		t.Fatalf("READDIR code %s", page.Code)
	}
	directory := attrFields(t, page.Attributes)
	if string(directory["kind"]) != `"DIRECTORY"` || string(directory["object_home"]) != `"`+root.Home+`"` || string(directory["object_allocation"]) != `"`+root.Allocation+`"` || string(directory["revision"]) == "0" {
		t.Fatalf("directory attributes %s do not describe the listed directory %s/%s", page.Attributes, root.Home, root.Allocation)
	}
	names := []string{}
	for _, entry := range page.Entries {
		attrFields(t, entry.Attributes)
		name, err := hex.DecodeString(entry.Name)
		mustAllocation(t, err)
		names = append(names, string(name))
	}
	if got := strings.Join(names, ","); got != "group,group-tail,setgid,sticky" {
		t.Fatalf("listed %s", got)
	}
}
