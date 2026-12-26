package powercut

import (
	"encoding/json"
	"fmt"
	"os"
	"reflect"
	"slices"
	"strings"
)

// A field that is missing in a file of evidence reads as 0, false or "", and any of
// them can look good. So the tool writes every field, and a file without one is an
// error for the judge.

// oldRuns are the runs from before that: their empty fields are not in the files, and
// nobody looked at the block behind a rebuild (Power-cut.md, r3 and r4). They are named
// one by one, so that no later evidence passes for one of them.
var oldRuns = []string{"power-cut-20261223-r2", "power-cut-20261223-r3", "power-cut-20261223-r4"}

// neverAsked are the runs from before the tool read the daemon's log, that pass all the same:
// their review shows another way that each daemon volume went on from its kept store. The
// verdict says that nobody asked. They are named one by one, as oldRuns.
var neverAsked = []string{"power-cut-20261225-r6"}

// harmless is the rule for the start of a job; in an old run the reason alone counts.
func (e RoundEvidence) harmless(j Job, why string, b *BlockReport, synced int) bool {
	return harmless(j, why, b, synced) || e.old && rewritten.MatchString(why)
}

// whole refuses a file that lacks a field of v, at any depth.
func whole(path string, v any) error {
	raw, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	var tree any
	if err := json.Unmarshal(raw, &tree); err != nil {
		return err
	}
	if lack := lacking(tree, reflect.TypeOf(v).Elem()); lack != "" {
		return fmt.Errorf("%s: %s is missing", path, lack)
	}
	return nil
}

// lacking names the first field of type t that the JSON value does not have. null
// counts only for what can be empty: a pointer, a list or a map.
func lacking(value any, t reflect.Type) string {
	switch t.Kind() {
	case reflect.Pointer:
		if value == nil {
			return ""
		}
		return lacking(value, t.Elem())
	case reflect.Slice:
		list, _ := value.([]any)
		for i, x := range list {
			if lack := lacking(x, t.Elem()); lack != "" {
				return fmt.Sprintf("[%d]%s", i, lack)
			}
		}
		return ""
	case reflect.Map:
		m, _ := value.(map[string]any)
		for k, x := range m {
			if lack := lacking(x, t.Elem()); lack != "" {
				return "." + k + lack
			}
		}
		return ""
	case reflect.Struct:
		m, ok := value.(map[string]any)
		if !ok {
			return " an object"
		}
		return lackingField(m, t)
	}
	if value == nil {
		return " a value"
	}
	return ""
}

func lackingField(m map[string]any, t reflect.Type) string {
	for f := range t.Fields() {
		if !f.IsExported() {
			continue // the judge's own
		}
		if f.Anonymous {
			if lack := lackingField(m, f.Type); lack != "" {
				return lack
			}
			continue
		}
		name, option, _ := strings.Cut(f.Tag.Get("json"), ",")
		x, ok := m[name]
		if !ok && option == "omitempty" {
			continue // the tool leaves it out as well; gaps asks for it where it counts
		}
		if !ok {
			return "." + name
		}
		if lack := lacking(x, f.Type); lack != "" {
			return "." + name + lack
		}
	}
	return ""
}

// gaps adds what the files of a round that was cut must say about each other and do
// not: a hole, for nobody knows what it hides.
func (j *judge) gaps(e RoundEvidence) {
	hole := func(format string, args ...any) {
		j.holes = append(j.holes, fmt.Sprintf("round %d ", e.Round.Number)+fmt.Sprintf(format, args...))
	}
	planned := map[string]bool{}
	for _, job := range e.Round.Jobs {
		planned[job.Name] = true
		for _, k := range job.Keys() {
			planned[k] = true
			if e.Acks == nil || job.Resume {
				continue
			}
			if _, ok := e.Acks.Count[k]; !ok {
				hole("does not say how much of %s was acknowledged", k)
			}
		}
		if _, missed := e.missed(job); e.Acks != nil && e.Acks.CutAsked && !e.held(job) && !missed && !slices.Contains(e.Acks.Waiting, job.Name) {
			hole("does not say whether %s stood at its point", job.Name)
		}
	}
	for _, job := range e.Round.Jobs {
		if e.Acks != nil && !e.old && e.held(job) && syncedPoint(job.Point) && (e.Acks.Synced[job.Name] == 0 || e.Acks.SyncedThrough[job.Name] == 0) {
			hole("does not say how far %s had synced its files at %s", job.Name, job.Point)
		}
		if e.Acks != nil && job.Kind == KindDaemon && e.held(job) && e.Acks.Daemon[job.Name] == "" {
			hole("does not say whether %s was in a start at the cut", job.Name)
		}
	}
	for _, r := range e.Results {
		if !planned[r.Job] {
			hole("has a result for %q, which is not in its plan", r.Job)
		}
	}
	if e.Cut == nil {
		hole("has no cut.json")
	}
	if e.Acks == nil {
		return
	}
	for k := range e.Acks.Count {
		if !planned[k] {
			hole("has acknowledgements of %q, which is not in its plan", k)
		}
	}
}
