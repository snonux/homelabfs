package promotion

import (
	"crypto/sha256"
	"fmt"

	"git.buetow.org/homelabfs/internal/journal/record"
)

// Node bytes sort a < b < c < d < e, so UUID ties go to the earlier letter.
var (
	nodeA = launch(1)
	nodeB = launch(2)
	nodeC = launch(3)
	nodeD = launch(4)
	nodeE = launch(5)
	vol1  = volume(1)
	vol2  = volume(2)
)

func launch(n byte) record.Launch {
	var l record.Launch
	l.Node[0], l.Incarnation[0], l.Incarnation[1] = n, n, 1
	return l
}

// relaunch is a new incarnation of the same node.
func relaunch(l record.Launch) record.Launch {
	l.Incarnation[1]++
	return l
}

func volume(n byte) record.UUID {
	var u record.UUID
	u[0], u[1] = 0xF, n
	return u
}

func stream(o record.Launch) record.OriginStream {
	s := record.OriginStream{Epoch: 1, Origin: o.Node, Journal: o.Node}
	s.Cluster[0], s.Volume[0] = 0xC, 0xF
	return s
}

func refSalt(o record.Launch, seq uint64, kind uint16, salt string) record.NormalRef {
	h := sha256.Sum256(fmt.Appendf(nil, "%x/%d/%d/%s", o.Node, seq, kind, salt))
	return record.NormalRef{Stream: stream(o), Sequence: seq, Creator: o, Kind: kind, SHA256: record.Hash(h)}
}

func ref(o record.Launch, seq uint64, kind uint16) record.NormalRef { return refSalt(o, seq, kind, "") }

// ready is a fully eligible candidate with the given coverage of vol1.
func ready(l record.Launch, coverage uint64) Candidate {
	return Candidate{Launch: l, Admitted: true, Alive: true, Ready: true, Verified: true, Lineage: true, Reserved: true,
		Coverage: map[record.UUID]uint64{vol1: coverage}}
}

// members is one closure member volume whose R is {A, B, C}.
func members() []Member {
	return []Member{{Volume: vol1, Replicas: []record.UUID{nodeA.Node, nodeB.Node, nodeC.Node}}}
}
