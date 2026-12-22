package retention

import (
	"slices"

	"git.buetow.org/homelabfs/internal/journal/record"
)

// grantSurveys are the categories GrantFor needs surveyed on top of
// PinCategories, which Calculate checks itself: checkpoint and membership
// work in progress, and for Replica the removed replicas that are not yet
// protected-released (E4 tag 2); Calculate only knows the assigned ones.
var grantSurveys = []Category{CategoryReplica, CategoryCheckpoint, CategoryMembership}

// GrantFor turns Calculate's report into stream's E4 grant entry (task 105):
// one floor per wire tag, folded through the X01 mapping, and the highest
// sequence a trim may release under the report's safety window (0: nothing;
// callers must then not trim, because TrimConfig.Through 0 means no cap).
// surveyed is the report's Input.Surveyed. The floors carry no window: it is
// policy, not a dependency, and only the cap applies it. Unknown evidence of a
// category, or one of grantSurveys missing from surveyed, is UNKNOWN, which
// Trim refuses; a stream that is not in the report, a bad inventory or a
// reason without a wire tag makes every floor UNKNOWN.
func GrantFor(rep Report, surveyed []Category, stream record.OriginStream, checkpoint uint64) (StreamGrant, uint64) {
	floors := make([]record.CategoryFloor, record.RetentionCategories)
	for i := range floors {
		floors[i] = record.CategoryFloor{Category: uint16(i + 1), State: record.FloorNone}
	}
	unknown := func(i int) { floors[i].State, floors[i].Floor = record.FloorUnknown, 0 }
	all := func() {
		for i := range floors {
			unknown(i)
		}
	}
	for _, c := range grantSurveys {
		if tag, err := c.WireTag(); err == nil && !slices.Contains(surveyed, c) {
			unknown(int(tag) - 1)
		}
	}
	for _, r := range rep.Reasons {
		if r.Stream != stream && r.Stream != (record.OriginStream{}) || r.Category == CategoryWindow {
			continue
		}
		tag, err := r.Category.WireTag()
		if err != nil {
			all()
			continue
		}
		f := &floors[tag-1]
		switch {
		case r.Unknown || r.Keep == 0:
			unknown(int(tag) - 1)
		case f.State == record.FloorNone || f.State == record.FloorAt && r.Keep < f.Floor:
			f.State, f.Floor = record.FloorAt, r.Keep
		}
	}
	i := slices.IndexFunc(rep.Streams, func(s StreamReport) bool { return s.Stream == stream })
	if i < 0 {
		all()
	}
	through := uint64(0)
	if i >= 0 && !slices.ContainsFunc(floors, func(f record.CategoryFloor) bool { return f.State == record.FloorUnknown }) {
		through = min(rep.Streams[i].ReclaimThrough, checkpoint)
	}
	return StreamGrant{Stream: stream, Checkpoint: checkpoint, Floors: floors}, through
}
