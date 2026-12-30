package normalnode

import (
	"errors"
	"testing"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
)

// A cold start rests on this: no sequencer ever told a client of a write (takeover.Equivalents, which the daemon calls with true). Whoever
// opens a client path at A has to change that word first, and with it this test.
func TestNoSequencerServesAClient(t *testing.T) {
	c := newClientWorldWith(t, 1500, ClientOptions{Numbered: true})
	commands := intentCommands()
	for name, op := range map[string]fsapi.Operation{"lookup": fsapi.Lookup, "getattr": fsapi.Getattr, "read": fsapi.Read, "readdir": fsapi.Readdir, "readlink": fsapi.Readlink} {
		commands[name] = fsapi.Command{Operation: op, Unreferenced: op == fsapi.Lookup}
	}
	client := c.clients[roleA]
	for name, command := range commands {
		command.Mount = c.authority.Volumes[0].Volume
		for _, object := range []*fsapi.ObjectID{&command.Object, &command.Parent, &command.Destination} {
			if object.Valid() {
				object.Home = command.Mount
			}
		}
		if command.DestinationMount.Valid() {
			command.DestinationMount = command.Mount
		}
		for role, refused := range map[int]bool{roleA: true, roleB: false, roleC: false} {
			if err := c.clients[role].Dispatch(t.Context(), fsapi.NewRequest(fsapi.Cred{}), command.Clone()); errors.Is(err, fsapi.Unsupported) != refused {
				t.Errorf("%s at node %d: %v", name, role, err)
			}
		}
	}
	if _, err := client.MutationSession(); !errors.Is(err, fsapi.Unsupported) {
		t.Errorf("a session of numbered calls: %v", err)
	}
}

// The manifest says which kind of takeover it was, and each node knows that by itself: B's launch of old leads, or it is over.
func TestTheTriggerOfAManifest(t *testing.T) {
	old := record.NormalAuthority{Sequencer: planLaunchOf(1, 11), OwnerPartner: planLaunchOf(2, 12)}
	for want, next := range map[uint8]record.Launch{record.ManifestSequencer: planLaunchOf(2, 12), record.ManifestCold: planLaunchOf(2, 13)} {
		if got := triggerOf(old, record.NormalAuthority{Sequencer: next, OwnerPartner: planLaunchOf(3, 14)}); got != want {
			t.Errorf("%v: %d, want %d", next, got, want)
		}
	}
}
