package normalnode

import (
	"bytes"
	"errors"
	"io"
	"slices"
	"sync"
	"testing"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/sim"
)

// The IDs of one launch have one beginning and the next number each, whoever asks at the same time, and none comes twice.
func TestOperationIDsFollowEachOther(t *testing.T) {
	var row, other operationIDs
	var mu sync.Mutex
	var ids []fsapi.UUID
	var wg sync.WaitGroup
	for range 8 {
		wg.Go(func() {
			for range 200 {
				id, err := row.next()
				if err != nil {
					t.Error(err)
				}
				mu.Lock()
				ids = append(ids, id)
				mu.Unlock()
			}
		})
	}
	wg.Wait()
	slices.SortFunc(ids, func(a, b fsapi.UUID) int { return bytes.Compare(a[:], b[:]) })
	for i, id := range ids {
		want := ids[0]
		n := i + 1
		want[14], want[15] = byte(n>>8), byte(n)
		if id != want || !id.Valid() {
			t.Fatalf("ID %d is %v, and the first %v", n, id, ids[0])
		}
	}
	// Another Replication, also one of the same launch, has a beginning of its own.
	if id, err := other.next(); err != nil || bytes.Equal(id[:10], ids[0][:10]) {
		t.Fatalf("%v, %v", id, err)
	}
}

// Without a beginning, and behind the last number, there is no ID: none is made up and the row does not begin again.
func TestOperationIDsEnd(t *testing.T) {
	broken := errors.New("no random bytes")
	o := operationIDs{random: io.MultiReader(bytes.NewReader([]byte{1, 2, 3}), failingReader{broken})}
	if id, err := o.next(); !errors.Is(err, broken) || id.Valid() {
		t.Fatalf("%v, %v", id, err)
	}
	o.random = nil
	first, err := o.next()
	if err != nil {
		t.Fatal(err)
	}
	o.last = lastOperation - 1
	last, err := o.next()
	if err != nil || last == first || !bytes.Equal(last[10:], bytes.Repeat([]byte{255}, 6)) || !bytes.Equal(last[:10], first[:10]) {
		t.Fatalf("%v, %v", last, err)
	}
	for range 2 {
		if id, err := o.next(); !errors.Is(err, fsapi.NoSpace) || id.Valid() {
			t.Fatalf("behind the last: %v, %v", id, err)
		}
	}
}

type failingReader struct{ err error }

func (f failingReader) Read([]byte) (int, error) { return 0, f.err }

// A client takes its operations from the row only under an authority with transactions, and each claim of the same call has
// the next one. Without the second key a new object keeps an ID of its own.
func TestClientOperationsFromTheRow(t *testing.T) {
	volume := sim.UUID(1, "volume")
	stream := record.OriginStream{Cluster: sim.UUID(1, "cluster"), Volume: volume}
	create := fsapi.Command{Operation: fsapi.Create, Mount: volume, Parent: fsapi.ObjectID{Home: volume, Allocation: sim.UUID(1, "root")}, Name: "file", Mode: 0o644, Flags: clientFlags}
	c := &Client{view: sim.UUID(1, "view"), repl: &Replication{roles: &roleState{}}}
	var before fsapi.UUID
	for i, call := range []clientCall{{row: true}, {row: true, names: true}, {row: true}, {}, {row: true}} {
		call.request, call.command = fsapi.NewRequest(roleOwner), create
		q, object, err := c.claim(call, stream, nil)
		if err != nil {
			t.Fatal(err)
		}
		if (object.Allocation == q.Operation) != call.names || q.Document.Internal.ID.Session.Nonce != q.Operation {
			t.Errorf("claim %d: operation %v makes %v", i, q.Operation, object)
		}
		if !call.row {
			if bytes.Equal(q.Operation[:10], before[:10]) {
				t.Errorf("claim %d is from the row", i)
			}
			continue
		}
		if i > 0 && (!bytes.Equal(q.Operation[:10], before[:10]) || q.Operation[15] != before[15]+1) {
			t.Errorf("claim %d: %v does not follow %v", i, q.Operation, before)
		}
		before = q.Operation
	}
}
