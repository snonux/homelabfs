package powercut

import (
	"encoding/json"
	"fmt"
	"slices"
	"strings"

	"git.buetow.org/homelabfs/internal/oldspace"
)

// What must hold in a round of a start case, wherever its cut fell. A round in which the very
// thing that the case is there to show has failed is a FAIL, or a hole where nobody can know. It
// is never one that only does not count: four of twelve such rounds would be free.

// passage is one start, between two looks at the workspaces.
type passage struct {
	before, after Look
	journal       string
	trim          bool
	where         string
	// known limits what is asked to workspaces that this look has too; nil: all of before.
	known *Look
}

// passages are the starts of the round itself, up to the cut, and those after it.
func (e RoundEvidence) passages(j Job, s StartResult) (out []passage) {
	found, _ := e.found()
	for i, l := range found {
		p := passage{before: l, after: s.Cut, journal: journalCut, trim: !j.Start.removes(), where: "in the round itself"}
		if i+1 < len(found) {
			p.after = found[i+1]
		} else {
			// What an earlier start of this round made was synced by nobody, but for its index.
			p.known = &found[0]
		}
		out = append(out, p)
	}
	before := s.Cut
	for i, step := range s.Steps {
		out = append(out, passage{before: before, after: step.After, journal: step.Journal, trim: step.Trim, where: fmt.Sprintf("after start %d (journal: %s)", i+1, step.Journal)})
		before = step.After
	}
	return out
}

// found are the looks before each start of the round.
func (e RoundEvidence) found() (out []Look, err error) {
	if e.Acks == nil {
		return nil, nil
	}
	for _, s := range e.Acks.Seen {
		if s.What == seenFound {
			var l Look
			if err := json.Unmarshal([]byte(s.Of), &l); err != nil {
				return nil, err
			}
			out = append(out, l)
		}
	}
	return out, nil
}

// went names what is gone, or has lost a part, and had to stay.
func (e RoundEvidence) went(j Job, s StartResult) (out []string) {
	for _, p := range e.passages(j, s) {
		for _, x := range p.before.Spaces {
			if p.known != nil {
				if _, old := p.known.of(x.ID); !old {
					continue
				}
			}
			if why := p.lost(j, s, x); why != "" {
				out = append(out, fmt.Sprintf("evidence went: the workspace %s (%s) %s %s", x.ID, x.name(), why, p.where))
			}
		}
	}
	return out
}

// lost says how x suffered in the start, "" if it did not or was free to go.
func (p passage) lost(j Job, s StartResult, x Space) string {
	free := j.Start.removes() && !p.trim && p.before.free(x, p.journal, s.Since)
	if x.ID == p.before.Last && p.after.Last == p.before.Last {
		free = false // LAST names it still, so no start has proven another one
	}
	if _, cut := s.Cut.of(x.ID); !cut && p.journal == journalOlder {
		free = true // the start before made it from this same older journal
	}
	now, there := p.after.of(x.ID)
	less := now.Files < x.Files || now.Bytes < x.Bytes || x.Progress && !now.Progress
	size := fmt.Sprintf("%d files of %d, %d bytes of %d", now.Files, x.Files, now.Bytes, x.Bytes)
	switch {
	case !there && !free:
		return "is gone"
	case !there || !less || x.ID == p.before.Reuse: // a start with trim works in that one
		return ""
	case !free:
		return "lost a part (" + size + ")"
	case now.Marker != oldspace.Removing && now.Progress:
		return "looks whole and is not (" + size + "), as nothing says that its removal began,"
	}
	return ""
}

// leftOver are those that the last start could remove, and did not although it had looked at all.
func (s StartResult) leftOver(j Job) (out []Space) {
	n := len(s.Steps) - 1
	before := s.Cut
	if n > 0 {
		before = s.Steps[n-1].After
	}
	last := s.Steps[n]
	if !j.Start.removes() || last.Error != "" || last.Journal != journalCut {
		return nil
	}
	for _, x := range before.Spaces {
		if _, there := last.After.of(x.ID); there && x.ID != last.After.Last && before.free(x, journalCut, s.Since) {
			out = append(out, x)
		}
	}
	return out
}

// after says that the round saw what, and behind the last of behind.
func (e RoundEvidence) after(what string, behind ...string) bool {
	at := -1
	for i, s := range e.Acks.Seen {
		if s.What == what {
			at = i
		} else if slices.Contains(behind, s.What) {
			at = -1
		}
	}
	return at >= 0
}

// spaceErrors are the texts of a refusal for want of space: the daemon's own check, its error code,
// and what FreeBSD and Linux say.
var spaceErrors = []string{"not enough free space for a start", "NO_SPACE", "disc quota exceeded", "disk quota exceeded", "no space left on device"}

// forSpace says that the round's start was refused for want of space, behind the fall of the quota.
// Only the daemon's last word counts, its error: a log near the quota speaks of NO_SPACE anyway. And
// of that only the first part, the reason: behind it stands what the close then met, at the quota too.
func (e RoundEvidence) forSpace() bool {
	s, _ := e.seen(seenRefused)
	i := strings.LastIndex(s.Of, "homelabfs: ")
	if i < 0 || strings.Contains(s.Of, "panic:") || strings.Contains(s.Of, "fatal error:") {
		return false
	}
	reason, _, _ := strings.Cut(s.Of[i:], "; ")
	return e.after(seenQuota, seenMissed) && slices.ContainsFunc(spaceErrors, func(x string) bool { return strings.Contains(reason, x) })
}

// broke names what the daemon had made durable, or had to do, and the disk or the log denies.
func (e RoundEvidence) broke(j Job, r Result) (out []string) {
	for i, step := range r.Start.Steps {
		if step.Journal == journalCut && slices.ContainsFunc(step.Said, func(l string) bool { return strings.Contains(l, saidAhead) }) {
			out = append(out, fmt.Sprintf("start %d says of the journal that the cut left that it has lost its end", i+1))
		}
	}
	if e.Acks == nil {
		return out
	}
	out = append(out, e.brokeLast(r)...)
	switch j.Start.Case {
	case startReplay:
		out = append(out, e.brokeStarting(r)...)
	case startAfterLast, startStop, startCounter:
		if e.after(seenServes, seenStarting) {
			out = append(out, e.brokeNames(r, "the daemon served", true)...)
		}
	case startRemoval:
		out = append(out, e.brokeRemoval(j, r)...)
		if s, refused := e.seen(seenRefused); refused && e.after(seenRefused, seenMissed) && !e.forSpace() {
			out = append(out, fmt.Sprintf("the start of the round was refused, and not for want of space at its quota: %.400s", s.Of))
		}
	case startTrim:
		out = append(out, e.brokeReuse(j, r)...)
	}
	return out
}

// brokeLast: LAST is replaced by a rename, so wherever the cut falls it names what it named before
// the round's last start, or the workspace that this one made.
func (e RoundEvidence) brokeLast(r Result) []string {
	found, err := e.found()
	if err != nil || len(found) == 0 || len(found[len(found)-1].Spaces) == 0 {
		return nil // nothing to compare with, and that is a hole of its own
	}
	before, is := found[len(found)-1], r.Start.Cut.Last
	starting, saw := e.seen(seenStarting)
	if _, old := before.of(is); is == before.Last || is != "" && !old && (!saw || is == starting.Of) {
		return nil
	}
	return []string{fmt.Sprintf("before the round's last start LAST named %q, and after the cut it names %q, which is neither that nor a new workspace", before.Last, is)}
}

// brokeStarting: a new workspace, its name and its marker are synced before anything is in it.
func (e RoundEvidence) brokeStarting(r Result) []string {
	starting, a := e.seen(seenStarting)
	held, b := e.seen(seenHeld)
	x, there := r.Start.Cut.of(starting.Of)
	if !a || !b || strings.HasPrefix(held.Of, "0 of ") || there && x.Marker != "" {
		return nil
	}
	return []string{fmt.Sprintf("the new workspace had objects (%s), so it and its marker were synced, and the cut took one of them (there: %v)", held.Of, there)}
}

// brokeNames: before it serves, and before it removes anything, the daemon syncs its index, LAST,
// and then the marker that says that it serves. A full disk may refuse the marker (marked is false).
func (e RoundEvidence) brokeNames(r Result, why string, marked bool) []string {
	starting, ok := e.seen(seenStarting)
	if !ok {
		return nil
	}
	x, there := r.Start.Cut.of(starting.Of)
	why += ", so this was synced, and the cut took it: "
	switch {
	case !there:
		return []string{why + "the workspace " + starting.Of}
	case r.Start.Cut.Last != starting.Of:
		return []string{why + fmt.Sprintf("LAST names %q, and not the new workspace", r.Start.Cut.Last)}
	case marked && (x.Marker != oldspace.Marker && x.Marker != oldspace.Stopped || !x.Progress):
		return []string{why + fmt.Sprintf("the new workspace has the marker %q, progress %v", x.name(), x.Progress)}
	}
	return nil
}

// brokeRemoval: a removal begins behind LAST, and its first step is synced before any object goes.
func (e RoundEvidence) brokeRemoval(j Job, r Result) (out []string) {
	old, seen := e.seen(seenRemoval)
	if !seen || !e.after(seenRemoval, seenStarting) {
		return nil
	}
	out = e.brokeNames(r, "a removal had begun", j.Start.Quota == "")
	held, _ := e.seen(seenHeld)
	x, there := r.Start.Cut.of(old.Of)
	if there && !strings.HasPrefix(held.Of, "0 of ") && x.Marker != oldspace.Removing && x.Progress {
		out = append(out, fmt.Sprintf("objects of the old workspace were gone (%s), so the beginning of its removal was synced, and the cut took it: its marker is %q", held.Of, x.name()))
	}
	return out
}

// brokeReuse: before it serves a daemon with trim has synced REUSE.
func (e RoundEvidence) brokeReuse(j Job, r Result) []string {
	is, what := r.Start.Cut.Reuse, seenReuse
	if j.Point == pointRedo {
		if what = seenKilled; is != "" {
			return nil // the start behind the kill may have written another one
		}
	} else if !e.after(seenServes, seenReuse) {
		return nil
	}
	if s, ok := e.seen(what); ok && s.Of != is {
		return []string{fmt.Sprintf("the daemon served with the kept store %s, so REUSE was synced, and after the cut it names %q", s.Of, is)}
	}
	return nil
}

// doubts names what the case is there to show and the round did not.
func (e RoundEvidence) doubts(j Job, r Result) (out []string) {
	for i, step := range r.Start.Steps {
		if step.Journal == journalCut && slices.ContainsFunc(step.Said, func(l string) bool { return strings.Contains(l, saidUnread) }) {
			out = append(out, fmt.Sprintf("start %d could not compare a workspace with the journal", i+1))
		}
	}
	if e.Acks == nil {
		return out
	}
	if found, err := e.found(); err != nil || len(found) == 0 {
		out = append(out, "it did not say what lay in the workspaces before its start")
	}
	starting, ok := e.seen(seenStarting)
	if !ok || !j.Start.exchanged() || j.Start.Case == startCounter {
		return out
	}
	if r.Start.Cut.Last == starting.Of {
		if _, why := r.Start.ahead(starting.Of); why != "" {
			out = append(out, why)
		}
	}
	x, _ := r.Start.Cut.of(starting.Of)
	if s, stopped := e.seen(seenStopped); stopped && e.Cut != nil && e.Cut.GoneMS-s.AtMS >= 1000 && x.Marker != oldspace.Stopped {
		out = append(out, fmt.Sprintf("STOPPED was there %s before the cut, and after it the marker is %q", e.since(s), x.name()))
	}
	return out
}
