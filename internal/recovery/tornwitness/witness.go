package tornwitness

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/journal/segment"
)

const witnessFormat = "homelabfs.journal-witness/1"

// MaxWitness bounds a witness file: maxFound findings with their paths need far less.
const MaxWitness = 1 << 20

// Witness is the answer of one other node, which an operator carries to the stream's
// origin. Nothing signs it: whoever may run commands on the nodes is trusted. Check finds
// a file that was cut or changed by accident.
type Witness struct {
	Format   string   `json:"format"`
	Node     string   `json:"node"`
	Question Question `json:"question"`
	Disk     Result   `json:"disk"`
	Check    string   `json:"check"`
}

// Encode returns the file.
func (w Witness) Encode() ([]byte, error) {
	w.Format = witnessFormat
	sum, err := w.sum()
	if err != nil {
		return nil, err
	}
	w.Check = sum
	raw, err := json.MarshalIndent(w, "", " ")
	return append(raw, '\n'), err
}

func (w Witness) sum() (string, error) {
	w.Check = ""
	raw, err := json.Marshal(w)
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:]), err
}

// DecodeWitness reads a file of Encode and nothing else.
func DecodeWitness(raw []byte) (w Witness, err error) {
	d := json.NewDecoder(bytes.NewReader(raw))
	d.DisallowUnknownFields()
	if err := d.Decode(&w); err != nil {
		return w, fmt.Errorf("no whole witness: %w", err)
	}
	if _, err := d.Token(); !errors.Is(err, io.EOF) {
		return w, errors.New("no whole witness: more follows it")
	}
	sum, err := w.sum()
	if err != nil {
		return w, err
	}
	if w.Format != witnessFormat || w.Check != sum {
		return w, errors.New("no whole witness: another format, or it was changed")
	}
	return w, nil
}

type questionText struct {
	Stream   string `json:"stream"`
	Sequence uint64 `json:"sequence"`
}

// MarshalJSON writes the stream as an operator types it.
func (q Question) MarshalJSON() ([]byte, error) {
	return json.Marshal(questionText{StreamText(q.Stream), q.Sequence})
}

// UnmarshalJSON reads MarshalJSON.
func (q *Question) UnmarshalJSON(raw []byte) (err error) {
	var t questionText
	if err := json.Unmarshal(raw, &t); err != nil {
		return err
	}
	q.Sequence = t.Sequence
	q.Stream, err = ParseStream(t.Stream)
	return err
}

// StreamText is s as one word, in the order of the directories.
func StreamText(s record.OriginStream) string {
	return strings.TrimPrefix(segment.OriginDirectory(s), "origin-v3/")
}

// ParseStream reads StreamText.
func ParseStream(text string) (record.OriginStream, error) {
	s, ok := streamOf("origin-v3/" + text)
	if !ok || StreamText(s) != text {
		return s, fmt.Errorf("%q names no journal", text)
	}
	return s, nil
}
