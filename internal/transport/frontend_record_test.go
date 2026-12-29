package transport

import (
	"bytes"
	"reflect"
	"testing"

	"git.buetow.org/homelabfs/internal/journal/record"
)

func frontendRecordExample() FrontendRecord {
	c := frontendExample()
	return FrontendRecord{Header: c.Header, ID: c.ID, Body: []byte{0, 255, 1, 2, 3}}
}

func TestFrontendRecordRoundtrip(t *testing.T) {
	for _, n := range []int{1, 5, frontendRecord} {
		c := frontendRecordExample()
		c.Body = bytes.Repeat([]byte{9}, n)
		for _, size := range []int{0, 1, frontendRecord} {
			a, err := NewFrontendAnswer(c, bytes.Repeat([]byte{8}, size))
			if err != nil || CheckFrontendAnswer(c, a) != nil {
				t.Fatalf("%d and %d bytes: %v", n, size, err)
			}
			for _, m := range []any{c, a} {
				raw, err := EncodeFrontend(m)
				if err != nil {
					t.Fatal(err)
				}
				got, err := DecodeFrontend(raw)
				clear(raw) // the message owns its bytes
				if err != nil || reflect.TypeOf(got) != reflect.TypeOf(m) {
					t.Fatalf("%T: %T, %v", m, got, err)
				}
				if again, err := EncodeFrontend(got); err != nil || !bytes.Equal(again, mustFrontend(t, m)) {
					t.Fatalf("%T changed: %v", m, err)
				}
			}
		}
	}
}

func mustFrontend(t *testing.T, m any) []byte {
	t.Helper()
	raw, err := EncodeFrontend(m)
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

func TestFrontendRecordRefusals(t *testing.T) {
	c := frontendRecordExample()
	a, err := NewFrontendAnswer(c, []byte("reply"))
	if err != nil {
		t.Fatal(err)
	}
	long := make([]byte, frontendRecord+1)
	for name, m := range map[string]any{
		"an empty call":        FrontendRecord{Header: c.Header, ID: c.ID},
		"a long call":          FrontendRecord{Header: c.Header, ID: c.ID, Body: long},
		"a long answer":        FrontendAnswer{Header: a.Header, ID: a.ID, Call: a.Call, Body: long},
		"an answer to nothing": FrontendAnswer{Header: a.Header, ID: a.ID, Body: a.Body},
	} {
		if _, err := EncodeFrontend(m); err == nil {
			t.Errorf("%s was encoded", name)
		}
	}
	if _, err := NewFrontendAnswer(c, long); err == nil {
		t.Error("a long answer was made")
	}
	for name, change := range map[string]func(*FrontendAnswer){
		"direction": func(x *FrontendAnswer) { x.Header = c.Header },
		"ID":        func(x *FrontendAnswer) { x.ID = uid(99) },
		"call":      func(x *FrontendAnswer) { x.Call = record.Hash{1} },
	} {
		x := a
		change(&x)
		if CheckFrontendAnswer(c, x) == nil {
			t.Errorf("another %s was accepted", name)
		}
	}
	other := c
	other.Body = []byte("other")
	if CheckFrontendAnswer(other, a) == nil {
		t.Error("the answer of another call was accepted")
	}
	raw := mustFrontend(t, c)
	for n := range raw {
		if _, err := DecodeFrontend(raw[:n]); err == nil {
			t.Fatalf("%d of %d bytes were decoded", n, len(raw))
		}
	}
	for i := range raw {
		raw[i] ^= 1
		if _, err := DecodeFrontend(raw); err == nil {
			t.Fatalf("a wrong byte %d was decoded", i)
		}
		raw[i] ^= 1
	}
}
