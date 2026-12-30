package daemoncli

import (
	"encoding/binary"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"git.buetow.org/homelabfs/internal/journal/record"
)

func sealFile(suffix string) string {
	return fmt.Sprintf("takeover-report-v1/%s/%s%s", uuidN(60), uuidN(61), suffix)
}

// The seal of a report has the frame that a cut left the beginning of. That is no word that somebody has it: the end is
// set aside as any other. What the seal says of the journals counts as ever.
func TestTheRepairReadsTheSealOfAReport(t *testing.T) {
	for _, c := range []struct {
		name  string
		place uint64
		named string
	}{
		{"the report that was cut", 6, ""},
		{"a seal that has frame 6 of the journal", 7, "names frame 6"},
	} {
		t.Run(c.name, func(t *testing.T) {
			s, stream := tornAlone(t)
			last, err := record.NormalReference(nextFrame(t, stream, c.place-1))
			if err != nil {
				t.Fatal(err)
			}
			self := record.Launch{Node: stream.Origin, Incarnation: uuidN(61)}
			p := record.TransitionPromise{Transition: uuidN(60), PredecessorAuthority: record.Hash{1}, RegistryRevision: 1, Epoch: 9, Term: 9, Exclusions: []record.NormalRef{last}}
			frame, err := record.EncodeNormal(record.NormalRecord{Stream: stream, Sequence: c.place, Operation: uuidN(60), Creator: self, Payload: record.OriginCloseReport{
				Origin: self, Reporter: self, Promise: p, State: 3, LostRAM: true,
				Frontiers: []record.NormalFrontier{{Stream: stream, Received: c.place - 1, Durable: c.place - 1,
					Sources: []record.SourceCoverage{{Stream: stream, Holder: self, Through: c.place - 1, Last: last}}}},
			}})
			if err != nil {
				t.Fatal(err)
			}
			if c.named == "" {
				s.tear(1, stream, 6, frame, 150)
			}
			file := filepath.Join(s.configs[1].ControlDir, sealFile(".seal"))
			raw := append(binary.BigEndian.AppendUint32(nil, uint32(len(frame))), frame...)
			if err := errors.Join(os.MkdirAll(filepath.Dir(file), 0o700), os.WriteFile(file, raw, 0o600)); err != nil {
				t.Fatal(err)
			}
			out, err := s.command(1, "journal-repair-tail")
			said := out + errText(err)
			if c.named != "" {
				if !strings.Contains(said, c.named) || !strings.Contains(said, "takeover-report-v1/") {
					t.Fatal(said)
				}
				return
			}
			if !strings.Contains(said, "Nothing on this node's disk names it") {
				t.Fatal(said)
			}
			args := s.witnesses(stream, 6)
			if plan, err := s.command(1, "journal-repair-tail", args...); err != nil || !strings.Contains(plan, "a part of a report for a takeover") {
				t.Fatal(plan, err)
			}
			if done, err := s.command(1, "journal-repair-tail", append(args, "--confirm", s.dryRun(args))...); err != nil || !strings.Contains(done, "ends with frame 5") {
				t.Fatal(done, err)
			}
		})
	}
}
