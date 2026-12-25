package tornwitness

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"regexp"
	"slices"
	"strings"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/journal/segment"
)

// witnessFormat changes with what a scan looks for: a file of an older format did not look for
// all of it, and an empty field in it would read as "found nothing". Format 4 looks for losses
// that no daemon has seen (Result.Short), format 5 for what the emergency tools leave
// (Result.Emergency) and the marks (Result.Marked): a witness of an older binary looked for
// neither, and its silence would read as "found nothing" (REVIEW-cl5.md, K6).
// Format 7 says whether the disk has notes of a loss, whether its noting is whole and whether
// its copy proves to be younger (Result.Noted, Result.Incomplete, Result.Younger): an older
// witness did not look, and its silence would read as a disk without a note, or a whole noting.
const witnessFormat = "homelabfs.journal-witness/7"

// MaxWitness bounds a witness file. It has some 300 bytes for each journal on the disk, and
// every start of every node makes a journal.
const MaxWitness = 16 << 20

// Witness is the answer of one other node, which an operator carries to the stream's
// origin. Nothing signs it: whoever may run commands on the nodes is trusted. Check finds
// a file that was cut or changed by accident.
type Witness struct {
	Format string `json:"format"`
	Node   string `json:"node"`
	// Starts and Made say when the node was asked: how often its daemon had started, and
	// the time of its clock. Nothing can compare them with the node's state of today, so
	// they are for the operator.
	Starts   string   `json:"starts"`
	Made     string   `json:"made"`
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
	End      string `json:"end"`
	Starts   string `json:"origin_starts"`
}

// EndText names a cut end by its length and hash.
func EndText(length uint64, sum record.Hash) string { return fmt.Sprintf("%d-%x", length, sum) }

// StartsText names the state of a node by the incarnations that its control directory
// has, one for each start. Every start adds one and none is removed, so the text is another
// one after each. The files have no order that could say which is the latest.
func StartsText(incarnations []string) string {
	sorted := slices.Sorted(slices.Values(incarnations))
	return fmt.Sprintf("%d-%x", len(sorted), sha256.Sum256([]byte(strings.Join(sorted, "\n"))))
}

var markText = regexp.MustCompile(`^[0-9]+-[0-9a-f]{64}$`)

// Valid reports whether q is a whole question.
func (q Question) Valid() bool {
	return q.Sequence > 0 && markText.MatchString(q.End) && markText.MatchString(q.Starts)
}

// MarshalJSON writes the stream as an operator types it.
func (q Question) MarshalJSON() ([]byte, error) {
	return json.Marshal(questionText{StreamText(q.Stream), q.Sequence, q.End, q.Starts})
}

// UnmarshalJSON reads MarshalJSON.
func (q *Question) UnmarshalJSON(raw []byte) (err error) {
	var t questionText
	if err := json.Unmarshal(raw, &t); err != nil {
		return err
	}
	q.Sequence, q.End, q.Starts = t.Sequence, t.End, t.Starts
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
