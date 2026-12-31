package rollback

import (
	"crypto/sha256"
	"errors"
	"reflect"
	"testing"

	"git.buetow.org/homelabfs/internal/journal/record"
)

func TestAPaperReadsBackAndNothingElseDoes(t *testing.T) {
	id := record.UUID{1, 2}
	s := Statement{Node: id, Launches: []record.UUID{id}, Authorities: [][]byte{{3}}, Streams: []StatedStream{{Stream: record.OriginStream{Epoch: 1<<63 + 1}, Last: &record.NormalRef{Sequence: 9}}}, Set: &StatedSet{Set: id}}
	raw, err := s.Encode()
	if err != nil {
		t.Fatal(err)
	}
	if got, err := DecodeStatement(raw); err != nil || !reflect.DeepEqual(got, s) {
		t.Fatalf("%+v, %v", got, err)
	}
	sealed := func(text string) []byte {
		sum := sha256.Sum256([]byte(text))
		return append([]byte(text), sum[:]...)
	}
	for name, bad := range map[string][]byte{
		"empty": nil, "cut": raw[:len(raw)-1], "longer": append(append([]byte{}, raw...), 0), "damaged": append([]byte{raw[0] ^ 1}, raw[1:]...),
		"an unknown field": sealed(answerMagic + `{"Other":1}`), "two values": sealed(answerMagic + `{} {}`), "another spelling": sealed(answerMagic + `{}`),
	} {
		if _, err := DecodeStatement(bad); !errors.Is(err, ErrPaper) {
			t.Errorf("%s, as a statement: %v", name, err)
		}
		if _, err := DecodeAnswer(bad); !errors.Is(err, ErrPaper) {
			t.Errorf("%s, as an answer: %v", name, err)
		}
		if _, err := DecodeStart(bad); !errors.Is(err, ErrStart) {
			t.Errorf("%s, as a start: %v", name, err)
		}
	}
	if _, err := DecodeOrder(raw); !errors.Is(err, ErrPaper) {
		t.Errorf("a statement as an order: %v", err)
	}
}
