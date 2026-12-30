package daemoncli

// The second client of the failure rows in VMs (task 205; rows_vms_linux_test.go), beside vmLoad in the same daemon. Its calls show
// whether one counted twice, in part or not at all: records of one file, each at its own place, and one file that goes from name to
// name. A call without an answer stays in doubt until the client finds out by reading.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/fsapi"
)

const rowSize = 64 // of a record

func rowLog(client string) string         { return client + "log" }
func rowName(client string, n int) string { return client + "r" + itoa(n) }

func rowRecord(client string, n int) string {
	return fmt.Sprintf("%-*s\n", rowSize-1, fmt.Sprintf("record %d of %s", n, client))
}

// rows begins when the file "rows" is there. It says "log?" before a record is sent and "log!" once it is confirmed, and the same
// with "name" for a rename, where "name!" also comes when the client found the new name.
func (x *vmLoad) rows(ctx context.Context) {
	for {
		if _, err := os.Stat(x.dir + "/rows"); err == nil {
			break
		}
		if !vmBreath(ctx) {
			return
		}
	}
	go x.showsRows(ctx)
	var file fsapi.ObjectID
	for _, name := range []string{rowLog(x.name), rowName(x.name, 0)} {
		for {
			object, err := x.make(ctx, name)
			if err == nil {
				if name == rowLog(x.name) {
					file = object
				}
				break
			}
			if !vmBreath(ctx) {
				return
			}
		}
	}
	for n := 1; ctx.Err() == nil; n++ {
		for told := false; ctx.Err() == nil; vmBreath(ctx) { // "rows-hold" stops it between two calls
			if _, err := os.Stat(x.dir + "/rows-hold"); err != nil {
				break
			}
			if !told {
				fmt.Println("rests", x.name, n-1)
				told = true
			}
		}
		fmt.Println("log?", x.name, n)
		if _, err := x.call(ctx, fsapi.Command{Operation: fsapi.Write, Object: file, Offset: int64(n-1) * rowSize, Data: []byte(rowRecord(x.name, n))}); err == nil {
			fmt.Println("log!", x.name, n)
		}
		fmt.Println("name?", x.name, n)
		if x.renames(ctx, n) {
			fmt.Println("name!", x.name, n)
		}
	}
}

// vmBreath is false once ctx ended.
func vmBreath(ctx context.Context) bool {
	select {
	case <-ctx.Done():
		return false
	case <-time.After(vmPause):
		return true
	}
}

// renames gives the file its name n, once: a call without an answer is not repeated before the old name is seen.
func (x *vmLoad) renames(ctx context.Context, n int) bool {
	for ; ctx.Err() == nil; vmBreath(ctx) {
		root, err := x.serve.node.Client().Root()
		if err != nil {
			continue
		}
		look := func(name string) error {
			_, err := x.call(ctx, fsapi.Command{Operation: fsapi.Lookup, Parent: root, Name: name, Unreferenced: true})
			return err
		}
		if _, err = x.call(ctx, fsapi.Command{Operation: fsapi.RenameOp, Parent: root, Name: rowName(x.name, n-1), Destination: root, DestinationMount: uuidN(7), NewName: rowName(x.name, n), NoReplace: true}); err == nil {
			return true
		}
		for ; ctx.Err() == nil; vmBreath(ctx) {
			if err := look(rowName(x.name, n)); err == nil {
				return true
			} else if errors.Is(err, fsapi.NotFound) && look(rowName(x.name, n-1)) == nil {
				break // it did not count
			}
		}
	}
	return false
}

// rowsShown is what a node shows of the clients: each log, and which of the names that were asked for are there.
type rowsShown struct {
	Logs  map[string][]byte `json:"logs"`
	Names []string          `json:"names"`
	Error string            `json:"error,omitempty"`
}

// showsRows answers the file "rows-read", a rowsShown with the clients and the names to look for, with "rows-shown".
func (x *vmLoad) showsRows(ctx context.Context) {
	for ; ctx.Err() == nil; vmBreath(ctx) {
		raw, err := os.ReadFile(x.dir + "/rows-read")
		if err != nil {
			continue
		}
		var ask, got rowsShown
		if err = json.Unmarshal(raw, &ask); err == nil {
			got, err = x.shows(ctx, ask)
		}
		if err != nil {
			got.Error = err.Error()
		}
		if raw, err = json.Marshal(got); err == nil {
			err = errors.Join(os.Remove(x.dir+"/rows-read"), os.WriteFile(x.dir+"/rows-shown.part", raw, 0o600), os.Rename(x.dir+"/rows-shown.part", x.dir+"/rows-shown"))
		}
		if err != nil {
			fmt.Println("no rows:", err)
		}
	}
}

func (x *vmLoad) shows(ctx context.Context, ask rowsShown) (rowsShown, error) {
	got := rowsShown{Logs: map[string][]byte{}}
	root, err := x.serve.node.Client().Root()
	if err != nil {
		return got, err
	}
	for client := range ask.Logs {
		r, err := x.call(ctx, fsapi.Command{Operation: fsapi.Lookup, Parent: root, Name: rowLog(client), Unreferenced: true})
		if err != nil {
			return got, fmt.Errorf("%s: %w", rowLog(client), err)
		}
		object := r.Attr.Object
		for {
			r, err := x.call(ctx, fsapi.Command{Operation: fsapi.Read, Object: object, Offset: int64(len(got.Logs[client])), Size: 32 << 10})
			if err != nil {
				return got, fmt.Errorf("%s: %w", rowLog(client), err)
			}
			got.Logs[client] = append(got.Logs[client], r.Data...)
			if len(r.Data) == 0 {
				break
			}
		}
	}
	for _, name := range ask.Names {
		switch _, err := x.call(ctx, fsapi.Command{Operation: fsapi.Lookup, Parent: root, Name: name, Unreferenced: true}); {
		case err == nil:
			got.Names = append(got.Names, name)
		case !errors.Is(err, fsapi.NotFound):
			return got, fmt.Errorf("%s: %w", name, err)
		}
	}
	return got, nil
}

// rowsSaid is what a client said of its calls.
type rowsSaid struct{ logSent, logDone, nameSent, nameDone []int }

func rowsOf(said, client string) (r rowsSaid) {
	into := map[string]*[]int{"log?": &r.logSent, "log!": &r.logDone, "name?": &r.nameSent, "name!": &r.nameDone}
	for line := range strings.Lines(said) {
		var word, of string
		var n int
		if _, err := fmt.Sscanf(line, "%s %s %d", &word, &of, &n); err == nil && of == client && into[word] != nil {
			*into[word] = append(*into[word], n)
		}
	}
	return r
}

func lastOf(numbers []int) int {
	if len(numbers) == 0 {
		return 0
	}
	return slices.Max(numbers)
}

// asked are the names of the client that a node is asked for: all that it can have now, and some that it had.
func (r rowsSaid) asked(client string) (names []string) {
	for n := max(0, lastOf(r.nameDone)-8); n <= lastOf(r.nameSent)+2; n++ {
		names = append(names, rowName(client, n))
	}
	return names
}

// judge says what is wrong with what a node shows of the client. A record that was confirmed is there. One that was only sent is
// there or is not, and never in part. The file has one name, that of the last rename that counted or of one that was sent.
func (r rowsSaid) judge(client string, got rowsShown) (faults []string) {
	fault := func(text string, args ...any) { faults = append(faults, fmt.Sprintf(text, args...)) }
	content, sent := got.Logs[client], lastOf(r.logSent)
	if len(r.logDone) == 0 || len(r.nameDone) == 0 {
		fault("client %s has nothing that was confirmed", client)
	}
	if len(content)%rowSize != 0 || len(content) > sent*rowSize {
		fault("the log of %s has %d bytes for %d records", client, len(content), sent)
	}
	for n := 1; n <= sent; n++ {
		at := content[min(len(content), (n-1)*rowSize):min(len(content), n*rowSize)]
		if string(at) == rowRecord(client, n) {
			continue
		}
		if slices.Contains(r.logDone, n) {
			fault("record %d of %s was confirmed, and %q is there", n, client, at)
		} else if strings.Trim(string(at), "\x00") != "" {
			fault("record %d of %s is there in part: %q", n, client, at)
		}
	}
	var names []int
	for _, name := range got.Names {
		var n int
		if _, err := fmt.Sscanf(name, client+"r%d", &n); err == nil {
			names = append(names, n)
		}
	}
	if len(names) != 1 || names[0] < lastOf(r.nameDone) || names[0] > lastOf(r.nameSent) {
		fault("the file of %s has the names %v, the last rename that counted is %d and the last one sent %d", client, names, lastOf(r.nameDone), lastOf(r.nameSent))
	}
	return faults
}

// The judge takes what a crash can leave, and finds each fault that it is there for.
func TestRowJudge(t *testing.T) {
	said := rowsOf("log? b 1\nlog! b 1\nname? b 1\nname! b 1\nother b 7\nlog? c 9\nlog? b 2\nname? b 2\nname! b 2\nlog? b 3\nlog! b 3\nname? b 3\n", "b")
	if fmt.Sprint(said) != "{[1 2 3] [1 3] [1 2 3] [1 2]}" {
		t.Fatal(said)
	}
	if fmt.Sprint(said.asked("b")) != "[br0 br1 br2 br3 br4 br5]" {
		t.Fatal(said.asked("b"))
	}
	one, two, three, gap := rowRecord("b", 1), rowRecord("b", 2), rowRecord("b", 3), strings.Repeat("\x00", rowSize)
	for what, x := range map[string]struct {
		log   string
		names []string
		good  bool
	}{
		"all":                {one + two + three, []string{"br3"}, true},
		"neither in doubt":   {one + gap + three, []string{"br2"}, true},
		"a lost record":      {one + two, []string{"br3"}, false},
		"a gap":              {gap + two + three, []string{"br3"}, false},
		"in part":            {one + two[:20] + gap[20:] + three, []string{"br3"}, false},
		"in the wrong place": {one + one + three, []string{"br3"}, false},
		"twice":              {one + two + three + three, []string{"br3"}, false},
		"a rename undone":    {one + two + three, []string{"br1"}, false},
		"two names":          {one + two + three, []string{"br2", "br3"}, false},
		"no name":            {one + two + three, nil, false},
		"a name of nobody":   {one + two + three, []string{"br4"}, false},
	} {
		if f := said.judge("b", rowsShown{Logs: map[string][]byte{"b": []byte(x.log)}, Names: x.names}); (len(f) == 0) != x.good {
			t.Errorf("%s: %q", what, f)
		}
	}
	if len(rowsSaid{}.judge("b", rowsShown{})) == 0 {
		t.Error("a client that did nothing is good")
	}
}
