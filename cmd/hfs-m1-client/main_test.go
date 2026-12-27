package main

import (
	"io"
	"slices"
	"strings"
	"testing"
)

func TestParse(t *testing.T) {
	good := []string{"--disposable-validation", "--volume", "00000000-0000-4000-8000-000000000007", "--a", "127.0.0.1:20491", "--c", "127.0.0.1:20492",
		"--a-source", "127.0.0.1:900", "--c-source", "127.0.0.1:901"}
	o, err := parse(good, io.Discard)
	if err != nil || o.a.server.Port() != 20491 || o.c.server.Port() != 20492 || o.a.source.Port() != 900 || o.c.source.Port() != 901 {
		t.Fatalf("%+v, %v", o, err)
	}
	set := func(i int, v string) []string { a := slices.Clone(good); a[i] = v; return a }
	for name, args := range map[string][]string{
		"no consent":             good[1:],
		"no volume":              set(2, "volume"),
		"a private address":      set(4, "10.77.0.11:20491"),
		"one server for both":    set(6, "127.0.0.1:20491"),
		"an unreserved source":   set(8, "127.0.0.1:2000"),
		"one source for both":    set(10, "127.0.0.1:900"),
		"sources of two hosts":   set(10, "127.0.0.2:901"),
		"an address given twice": append(slices.Clone(good), "--a", "127.0.0.1:20493"),
		"a word too many":        append(slices.Clone(good), "more"),
	} {
		if _, err := parse(args, io.Discard); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}

func TestStopped(t *testing.T) {
	if err := stopped(strings.NewReader("B_STOPPED\n")); err != nil {
		t.Fatal(err)
	}
	for _, s := range []string{"", "B_STOPPED", "B_STOPPING\n", "yes, B_STOPPED\n"} {
		if stopped(strings.NewReader(s)) == nil {
			t.Errorf("%q: accepted", s)
		}
	}
}
