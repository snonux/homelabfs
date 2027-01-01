package takeover

// The room for what the other node brings (docs/spec/Takeover/21-a-node-that-comes-back.md, "The free space"). A node knows what it
// writes itself. What S2 brings it follows from the facts of both.

import (
	"fmt"
	"slices"

	"git.buetow.org/homelabfs/internal/journal/record"
)

// RoomSlot is more than one slot takes in a base: its answer, its ID and its object.
const RoomSlot = 1 << 10

// NeedsRoom is what helps against BlockRoom at the node where it is read, but for one that counts files. It is read before a stop, and at D5
// behind one. The controller has a line about each node of the pair, and says needsRoomThere.
const (
	NeedsRoom      = "a person: make room at this node" + needsRoom
	needsRoomThere = "a person: make room at the node that the reason names" + needsRoom
	needsRoom      = ", or raise the quota, and give the command again. Behind C1 the volume would stay closed until there is room. Remove nothing in the control directory or beside the authority file for it"
)

// PlaceName is how a person hears of a record.FactsPlace.
func PlaceName(place uint8) string {
	return map[uint8]string{record.PlaceJournals: "the directory of the journals", record.PlaceControl: "the control directory", record.PlaceBeside: "the directory of the authority file",
		record.PlaceBeside + 1: "the directory of the fence"}[place] // the last one is of no facts: only a node names it for itself
}

// Brought is how much more there comes to a place of a node, from what the other node of the pair has and it has not. Either is nil
// if a node does not know all of its journals: then it has a block for that, and to compare a part would find too much.
func Brought(place uint8, here, there *record.FactsSpace) (more uint64) {
	if here == nil || there == nil {
		return 0
	}
	if there.Slots > here.Slots {
		more = (there.Slots - here.Slots) * RoomSlot
	}
	if place != record.PlaceJournals {
		return more
	}
	has := map[record.OriginStream]uint64{}
	for _, j := range here.Journals {
		has[j.Stream] = j.Bytes
	}
	for _, j := range there.Journals {
		more += max(j.Bytes, has[j.Stream]) - has[j.Stream]
	}
	return more + there.Report
}

// RoomReason is short, as another node hears 128 bytes of it. more is the part of need that the other node brings, 0 if nobody asked.
func RoomReason(p record.FactsPlace, more uint64) string {
	up := func(bytes uint64) uint64 { return (bytes + 1<<20 - 1) >> 20 }
	out := fmt.Sprintf("%d MiB are free in %s, and a takeover may need %d", p.Free>>20, PlaceName(p.Place), up(p.Wants+more))
	if more > 0 {
		out += fmt.Sprintf(", with %d for what the other node brings", up(more))
	}
	return out
}

// rooms refuses a pair of which one node has no room for what it would write with all that the other one brings.
func (l *lines) rooms(here, there Facts) {
	for _, x := range [][2]Facts{{here, there}, {there, here}} {
		if x[0].Space == nil {
			continue
		}
		for _, p := range x[0].Space.Places {
			if more := Brought(p.Place, x[0].Space, x[1].Space); p.Free < p.Wants+more {
				l.add(BlockRoom, needsRoomThere, "node %s: %s", x[0].By.Node, RoomReason(p, more))
			}
		}
	}
}

// besideRooms are the blocks of f without those that rooms says with the whole number.
func (f Facts) besideRooms() []Line {
	if f.Space == nil {
		return f.Blocks
	}
	return slices.DeleteFunc(slices.Clone(f.Blocks), func(b Line) bool {
		return b.Name == BlockRoom && slices.ContainsFunc(f.Space.Places, func(p record.FactsPlace) bool { return b.Reason == RoomReason(p, 0) })
	})
}
