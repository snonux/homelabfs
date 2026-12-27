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

func TestParsePrivateAddresses(t *testing.T) {
	args := func(a, c, aSource, cSource string) []string {
		return []string{"--disposable-validation", "--volume", "00000000-0000-4000-8000-000000000007", "--a", a, "--c", c, "--a-source", aSource, "--c-source", cSource}
	}
	for _, good := range [][]string{
		args("10.77.0.11:20490", "10.77.0.13:20490", "10.77.0.14:900", "10.77.0.14:901"),
		args("172.16.0.1:20490", "172.31.0.1:20491", "192.168.1.4:900", "192.168.1.4:901"),
	} {
		o, err := parse(good, io.Discard)
		if err != nil || o.a.server.String() != good[4] || o.c.server.String() != good[6] || o.a.source.String() != good[8] || o.c.source.String() != good[10] {
			t.Errorf("%v: %+v, %v", good, o, err)
		}
	}
	for name, bad := range map[string][]string{
		"one host for both servers": args("10.77.0.11:20490", "10.77.0.11:20491", "10.77.0.14:900", "10.77.0.14:901"),
		"A on loopback":             args("127.0.0.1:20490", "10.77.0.13:20490", "10.77.0.14:900", "10.77.0.14:901"),
		"C on loopback":             args("10.77.0.11:20490", "127.0.0.1:20490", "10.77.0.14:900", "10.77.0.14:901"),
		"sources on loopback":       args("10.77.0.11:20490", "10.77.0.13:20490", "127.0.0.1:900", "127.0.0.1:901"),
		"servers on loopback":       args("127.0.0.1:20490", "127.0.0.1:20491", "10.77.0.14:900", "10.77.0.14:901"),
		"sources of two hosts":      args("10.77.0.11:20490", "10.77.0.13:20490", "10.77.0.14:900", "10.77.0.15:901"),
		"an unreserved source":      args("10.77.0.11:20490", "10.77.0.13:20490", "10.77.0.14:900", "10.77.0.14:1024"),
		"one source for both":       args("10.77.0.11:20490", "10.77.0.13:20490", "10.77.0.14:900", "10.77.0.14:900"),
		"a public address":          args("10.77.0.11:20490", "8.8.8.8:20490", "10.77.0.14:900", "10.77.0.14:901"),
		"past 172.16.0.0/12":        args("10.77.0.11:20490", "172.32.0.1:20490", "10.77.0.14:900", "10.77.0.14:901"),
		"link-local":                args("10.77.0.11:20490", "169.254.0.1:20490", "10.77.0.14:900", "10.77.0.14:901"),
		"shared address space":      args("10.77.0.11:20490", "100.64.0.1:20490", "10.77.0.14:900", "10.77.0.14:901"),
		"any address":               args("10.77.0.11:20490", "0.0.0.0:20490", "10.77.0.14:900", "10.77.0.14:901"),
		"a private IPv6 address":    args("10.77.0.11:20490", "[fd00::1]:20490", "10.77.0.14:900", "10.77.0.14:901"),
		"a mapped address":          args("10.77.0.11:20490", "[::ffff:10.77.0.13]:20490", "10.77.0.14:900", "10.77.0.14:901"),
		"no port":                   args("10.77.0.11:20490", "10.77.0.13", "10.77.0.14:900", "10.77.0.14:901"),
	} {
		if _, err := parse(bad, io.Discard); err == nil {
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
