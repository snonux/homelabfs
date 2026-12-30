package transport

import (
	"bytes"
	"slices"
	"testing"
)

// The restart of an origin that may have left a write open has bodies of its own.
func TestRestartOpenBodies(t *testing.T) {
	hash := bytes.Repeat([]byte{7}, 32)
	body := func(tag byte, payload []byte) []byte { return append(append(bytes.Clone(hash), tag), payload...) }
	two := JoinRestart([]byte("proof"), []byte("report"))
	small := func(n int) [][]byte { return slices.Repeat([][]byte{[]byte("x")}, n) }
	for what, tc := range map[string]struct {
		kind Kind
		body []byte
		ok   bool
	}{
		"proof and report":           {Status, body(RestartOpen, two), true},
		"with four frames":           {Status, body(RestartOpen, append(bytes.Clone(two), JoinRestart([]byte("a"), []byte("b"), []byte("c"), []byte("d"))...)), true},
		"with all it may have":       {Status, body(RestartOpen, append(bytes.Clone(two), JoinRestart(small(4+MaxReturns-1)...)...)), true},
		"with one part more":         {Status, body(RestartOpen, append(bytes.Clone(two), JoinRestart(small(4+MaxReturns)...)...)), false},
		"a proof alone":              {Status, body(RestartOpen, JoinRestart([]byte("proof"))), false},
		"an empty part":              {Status, body(RestartOpen, append(bytes.Clone(two), 0, 0, 0, 0)), false},
		"a part cut short":           {Status, body(RestartOpen, two[:len(two)-1]), false},
		"half a length":              {Status, body(RestartOpen, append(bytes.Clone(two), 0, 0)), false},
		"nothing":                    {Status, body(RestartOpen, nil), false},
		"too long":                   {Status, body(RestartOpen, JoinRestart([]byte("proof"), make([]byte, maxRestartOpen))), false},
		"a long one":                 {Status, body(RestartOpen, JoinRestart([]byte("proof"), make([]byte, maxRestartOpen-64))), true},
		"a seal":                     {StatusReply, body(RestartOpen, JoinRestart(make([]byte, 100))), true},
		"a seal and a grant":         {StatusReply, body(RestartOpen, JoinRestart(make([]byte, 60<<10), make([]byte, 60<<10))), true},
		"a seal and two grants":      {StatusReply, body(RestartOpen, JoinRestart([]byte("s"), []byte("g"), []byte("g"))), false},
		"a seal without a length":    {StatusReply, body(RestartOpen, make([]byte, 100)), false},
		"a long seal":                {StatusReply, body(RestartOpen, JoinRestart(make([]byte, maxRestartOpen))), false},
		"the end without a DECLINE":  {Status, body(RestartEnd, make([]byte, 32)), true},
		"the end with one":           {Status, body(RestartEnd, append(make([]byte, 32), JoinRestart([]byte("d"))...)), true},
		"the end with a fragment":    {Status, body(RestartEnd, append(make([]byte, 32), JoinRestart([]byte("f"), []byte("d"))...)), true},
		"the end with three":         {Status, body(RestartEnd, append(make([]byte, 32), JoinRestart([]byte("f"), []byte("d"), []byte("x"))...)), false},
		"the end with half a frame":  {Status, body(RestartEnd, make([]byte, 99)), false},
		"a short end":                {Status, body(RestartEnd, make([]byte, 31)), false},
		"a certificate":              {StatusReply, body(RestartEnd, make([]byte, 99)), true},
		"no certificate":             {StatusReply, body(RestartEnd, make([]byte, 32)), false},
		"a result":                   {Status, body(RestartFinish, make([]byte, 99)), true},
		"no result":                  {Status, body(RestartFinish, make([]byte, 32)), false},
		"the last word":              {StatusReply, body(RestartFinish, make([]byte, 32)), true},
		"a last word with more":      {StatusReply, body(RestartFinish, make([]byte, 33)), false},
		"an activation with a frame": {Status, body(RestartActivate, make([]byte, 99)), false},
		"a tag of nobody":            {Status, body(RestartFinish+1, make([]byte, 32)), false},
	} {
		if got := restartBody(Frame{Kind: tc.kind, Body: tc.body}); got != tc.ok {
			t.Errorf("%s: %v", what, got)
		}
	}
	parts, ok := SplitRestart(two)
	if !ok || len(parts) != 2 || string(parts[0]) != "proof" || string(parts[1]) != "report" {
		t.Fatalf("%q %v", parts, ok)
	}
	if _, ok := SplitRestart(nil); ok {
		t.Fatal("nothing has parts")
	}
}
