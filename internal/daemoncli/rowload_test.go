package daemoncli

// The second client of the failure rows in VMs (task 205; rows_vms_linux_test.go), beside vmLoad in the same daemon. Its calls show
// whether one was lost, counted in part, or counted again behind a later one: records of one file, two calls for each place, and one
// file that goes from name to name. A repeat that nothing came after leaves no trace. A rename without an answer stays in doubt until
// the client finds out by reading; a write without one is not repeated.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/fsapi"
)

const (
	rowSize  = 32 // of a record
	rowLives = 5 * time.Second
	rowNames = 8 // that the file goes through, over and over: the volume keeps 185 bytes of each name that it ever had
)

func rowLog(client string) string         { return client + "log" }
func rowName(client string, n int) string { return client + "r" + itoa(n%rowNames) }

// rowPlace is where write n goes. Each place is written twice, with another text.
func rowPlace(n int) int64 { return int64((n-1)/2) * rowSize }

func rowRecord(client string, n int) string {
	return strings.Repeat(fmt.Sprintf("write %d of %s;", n, client), rowSize)[:rowSize-1] + "\n" // so a half of it shows
}

// rowClient counts the calls that it began and those that ended, well or not.
type rowClient struct {
	*vmLoad
	begun, ended atomic.Int64
}

func (x *rowClient) call(ctx context.Context, c fsapi.Command) (fsapi.Result, error) {
	x.begun.Add(1)
	defer x.ended.Add(1)
	return x.vmLoad.call(ctx, c)
}

// lives says every few seconds that the client is there, and how many calls it began and ended.
func (x *rowClient) lives(ctx context.Context) {
	for n := 1; ; n++ {
		fmt.Println("lives", x.name, n, x.begun.Load(), x.ended.Load())
		select {
		case <-ctx.Done():
			return
		case <-time.After(rowLives):
		}
	}
}

// makes creates a file, or finds it, however long that takes.
func (x *rowClient) makes(ctx context.Context, name string) (object fsapi.ObjectID, ok bool) {
	for {
		x.begun.Add(1)
		object, err := x.make(ctx, name)
		x.ended.Add(1)
		if err == nil {
			return object, true
		}
		if !vmBreath(ctx) {
			return object, false
		}
	}
}

// rows begins when the file "rows" is there. It says "log?" before a record is sent and "log!" once it is confirmed, and the same
// with "name" for a rename, where "name!" also comes when the client found the new name. "gone" says that the file had lost its name
// before the client first asked for the next one.
func (load *vmLoad) rows(ctx context.Context) {
	x := &rowClient{vmLoad: load}
	for {
		if _, err := os.Stat(x.dir + "/rows"); err == nil {
			break
		}
		if !vmBreath(ctx) {
			return
		}
	}
	go x.showsRows(ctx)
	go x.lives(ctx)
	file, ok := x.makes(ctx, rowLog(x.name))
	if !ok {
		return
	}
	if _, ok := x.makes(ctx, rowName(x.name, 0)); !ok {
		return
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
		for _, k := range []int{2*n - 1, 2 * n} {
			fmt.Println("log?", x.name, k)
			if _, err := x.call(ctx, fsapi.Command{Operation: fsapi.Write, Object: file, Offset: rowPlace(k), Data: []byte(rowRecord(x.name, k))}); err == nil {
				fmt.Println("log!", x.name, k)
			}
			x.paces(ctx)
		}
		fmt.Println("name?", x.name, n)
		if x.renames(ctx, n) {
			fmt.Println("name!", x.name, n)
		}
		x.paces(ctx)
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

// renames gives the file its name n, once: a call without an answer is not repeated before the old name is seen. The first call must
// find the old name, or a rename that counted is lost or an older one counted twice, which the names hide as they come again.
func (x *rowClient) renames(ctx context.Context, n int) bool {
	for first := true; ctx.Err() == nil; vmBreath(ctx) {
		root, err := x.serve.node.Client().Root()
		if err != nil {
			continue
		}
		look := func(name string) error {
			_, err := x.call(ctx, fsapi.Command{Operation: fsapi.Lookup, Parent: root, Name: name, Unreferenced: true})
			return err
		}
		if _, err = x.call(ctx, fsapi.Command{Operation: fsapi.RenameOp, Parent: root, Name: rowName(x.name, n-1), Destination: root, DestinationMount: x.volume, NewName: rowName(x.name, n), NoReplace: true}); err == nil {
			return true
		}
		if first && errors.Is(err, fsapi.NotFound) {
			fmt.Println("gone", x.name, n)
		}
		first = false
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
func (x *rowClient) showsRows(ctx context.Context) {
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

func (x *rowClient) shows(ctx context.Context, ask rowsShown) (rowsShown, error) {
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
type rowsSaid struct{ logSent, logDone, nameSent, nameDone, gone []int }

func rowsOf(said, client string) (r rowsSaid) {
	into := map[string]*[]int{"log?": &r.logSent, "log!": &r.logDone, "name?": &r.nameSent, "name!": &r.nameDone, "gone": &r.gone}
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

// rowsAsked are all names that the file of the client can have.
func rowsAsked(client string) (names []string) {
	for n := range rowNames {
		names = append(names, rowName(client, n))
	}
	return names
}

// judge says what is wrong with what a node shows of the client. At each place is the last write that was confirmed there, or one that
// has no answer: such a call may count late, or not at all, but never in part. The file has one name, that of the last rename that
// counted or of one that was sent behind it. Names come again after rowNames renames, so just as many lost ones show only by the records
// that are lost with them. late are the places where a call without an answer stands over a later one that was
// confirmed: it came late, or the later one is lost, and nobody can tell which.
func (r rowsSaid) judge(client string, got rowsShown) (faults []string, late []int) {
	fault := func(text string, args ...any) { faults = append(faults, fmt.Sprintf(text, args...)) }
	content, places := got.Logs[client], (lastOf(r.logSent)+1)/2
	if len(r.logDone) == 0 || len(r.nameDone) == 0 {
		fault("client %s has nothing that was confirmed", client)
	}
	if len(content)%rowSize != 0 || len(content) > places*rowSize {
		fault("the log of %s has %d bytes for %d records", client, len(content), places)
	}
	empty := func(b []byte) bool { return strings.Trim(string(b), "\x00") == "" }
	if n := len(content); n != 0 && empty(content[max(0, n-rowSize):]) {
		fault("the log of %s has the size of its last record and not the record", client)
	}
	for p := range places {
		at := content[min(len(content), p*rowSize):min(len(content), (p+1)*rowSize)]
		first, second := 2*p+1, 2*p+2
		sure := slices.Contains(r.logDone, first) || slices.Contains(r.logDone, second)
		good := empty(at) && !sure
		if string(at) == rowRecord(client, first) {
			good = !slices.Contains(r.logDone, second) || !slices.Contains(r.logDone, first)
			if good && slices.Contains(r.logDone, second) {
				late = append(late, first)
			}
		} else if string(at) == rowRecord(client, second) {
			good = slices.Contains(r.logSent, second)
		}
		if !good {
			fault("the place of the writes %d and %d of %s, confirmed or not (%v), has %q", first, second, client, sure, at)
		}
	}
	if len(r.gone) != 0 {
		fault("the file of %s had lost its name before the renames %v", client, r.gone)
	}
	var names []string
	for _, name := range got.Names {
		if strings.HasPrefix(name, client+"r") {
			names = append(names, name)
		}
	}
	good := false
	for n := lastOf(r.nameDone); n <= lastOf(r.nameSent); n++ {
		good = good || len(names) == 1 && names[0] == rowName(client, n)
	}
	if !good || lastOf(r.nameSent)-lastOf(r.nameDone) >= rowNames {
		fault("the file of %s has the names %v, the last rename that counted is %d and the last one sent %d", client, names, lastOf(r.nameDone), lastOf(r.nameSent))
	}
	return faults, late
}

// The judge takes what a crash can leave, and finds each fault that it is there for.
func TestRowJudge(t *testing.T) {
	said := rowsOf("log? b 1\nlog! b 1\nlog? b 2\nlog! b 2\nname? b 1\nname! b 1\nother b 7\nlog? c 9\nlog? b 3\nlog? b 4\nlog! b 4\nname? b 2\nname! b 2\nlog? b 5\nname? b 3\n", "b")
	if fmt.Sprint(said) != "{[1 2 3 4 5] [1 2 4] [1 2 3] [1 2] []}" {
		t.Fatal(said)
	}
	if rowName("b", 9) != "br1" || fmt.Sprint(rowsAsked("b")) != "[br0 br1 br2 br3 br4 br5 br6 br7]" {
		t.Fatal(rowsAsked("b"))
	}
	w, gap := func(n int) string { return rowRecord("b", n) }, strings.Repeat("\x00", rowSize)
	for what, x := range map[string]struct {
		log   string
		names []string
		good  bool
	}{
		"all":                         {w(2) + w(4) + w(5), []string{"br3"}, true},
		"nothing that is in doubt":    {w(2) + w(4), []string{"br2"}, true},
		"one in doubt that came late": {w(2) + w(3) + w(5), []string{"br3"}, true},
		"a confirmed one again":       {w(1) + w(4) + w(5), []string{"br3"}, false},
		"a lost record":               {w(2), []string{"br3"}, false},
		"a gap":                       {gap + w(4) + w(5), []string{"br3"}, false},
		"in part":                     {w(2) + w(4)[:20] + gap[20:] + w(5), []string{"br3"}, false},
		"in doubt and in part":        {w(2) + w(4) + w(5)[:20] + gap[20:], []string{"br3"}, false},
		"in doubt, and only its size": {w(2) + w(4) + gap, []string{"br3"}, false},
		"a half of each":              {w(2) + w(4)[:10] + w(3)[10:] + w(5), []string{"br3"}, false},
		"in the wrong place":          {w(2) + w(2) + w(5), []string{"br3"}, false},
		"one that was never sent":     {w(2) + w(4) + w(6), []string{"br3"}, false},
		"one record more":             {w(2) + w(4) + w(5) + w(5), []string{"br3"}, false},
		"a rename undone":             {w(2) + w(4) + w(5), []string{"br1"}, false},
		"two names":                   {w(2) + w(4) + w(5), []string{"br2", "br3"}, false},
		"an old name again":           {w(2) + w(4) + w(5), []string{"br0", "br3"}, false},
		"no name":                     {w(2) + w(4) + w(5), nil, false},
		"a name that was never sent":  {w(2) + w(4) + w(5), []string{"br4"}, false},
	} {
		f, late := said.judge("b", rowsShown{Logs: map[string][]byte{"b": []byte(x.log)}, Names: x.names})
		if (len(f) == 0) != x.good || (len(late) != 0) != strings.Contains(what, "late") {
			t.Errorf("%s: %q, late %v", what, f, late)
		}
	}
	said = rowsOf("log? b 1\nlog! b 1\nname? b 1\nname! b 1\nname? b 2\ngone b 2\nname! b 2\n", "b")
	if f, _ := said.judge("b", rowsShown{Logs: map[string][]byte{"b": []byte(w(1))}, Names: []string{"br2"}}); len(f) != 1 {
		t.Errorf("a name that was gone: %q", f)
	}
	if f, _ := (rowsSaid{}).judge("b", rowsShown{}); len(f) == 0 {
		t.Error("a client that did nothing is good")
	}
}
