//go:build linux

package csicommand

import (
	"bufio"
	"net"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"

	"github.com/godbus/dbus/v5"
)

// manager is systemd's bus interface, as far as the launcher uses it.
type manager struct {
	mu    sync.Mutex
	calls [][]any
	units []busUnit
	fail  *dbus.Error
}

func (m *manager) record(call ...any) *dbus.Error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.calls = append(m.calls, call)
	return m.fail
}

func (m *manager) ListUnitsByPatterns(states, patterns []string) ([]busUnit, *dbus.Error) {
	return m.units, m.record("list", states, patterns)
}

func (m *manager) StopUnit(name, mode string) (dbus.ObjectPath, *dbus.Error) {
	return "/job/1", m.record("stop", name, mode)
}

func (m *manager) StartTransientUnit(name, mode string, properties []busProperty, aux []struct {
	Name       string
	Properties []busProperty
}) (dbus.ObjectPath, *dbus.Error) {
	return "/job/2", m.record("start", name, mode, properties, len(aux))
}

type broker struct{}

func (broker) Hello() (string, *dbus.Error) { return ":1.1", nil }

// handshaken lets the library, which has only the client's side of the
// handshake, serve a connection whose handshake is over: the library talks to in
// until it says BEGIN.
type handshaken struct {
	net.Conn
	in    *strings.Reader
	rest  *bufio.Reader // the client does not wait after BEGIN
	begun bool
}

func (h *handshaken) Read(p []byte) (int, error) {
	if h.in.Len() != 0 {
		return h.in.Read(p)
	}
	return h.rest.Read(p)
}

func (h *handshaken) Write(p []byte) (int, error) {
	if !h.begun {
		h.begun = strings.HasPrefix(string(p), "BEGIN")
		return len(p), nil
	}
	return h.Conn.Write(p)
}

// serveBus is one connection's bus: the handshake by hand, then the objects.
func serveBus(t *testing.T, l net.Listener, m *manager) {
	c, err := l.Accept()
	if err != nil {
		return
	}
	r := bufio.NewReader(c)
	for {
		line, err := r.ReadString('\n')
		if err != nil {
			return
		}
		line = strings.TrimSpace(strings.TrimPrefix(line, "\x00"))
		reply := "OK 0123456789abcdef0123456789abcdef\r\n"
		switch {
		case line == "BEGIN":
			conn, err := dbus.NewConn(&handshaken{Conn: c, rest: r, in: strings.NewReader("REJECTED EXTERNAL\r\nOK 00\r\n")})
			if err != nil {
				t.Error(err)
				return
			}
			_ = conn.Export(broker{}, "/org/freedesktop/DBus", "org.freedesktop.DBus")
			_ = conn.Export(m, "/org/freedesktop/systemd1", "org.freedesktop.systemd1.Manager")
			if err := conn.Auth([]dbus.Auth{dbus.AuthExternal("0")}); err != nil { // it starts the reader
				t.Error(err)
			}
			return
		case line == "AUTH":
			reply = "REJECTED EXTERNAL\r\n"
		case strings.HasPrefix(line, "NEGOTIATE"):
			reply = "AGREE_UNIX_FD\r\n"
		}
		if _, err := c.Write([]byte(reply)); err != nil {
			return
		}
	}
}

func connect(t *testing.T, m *manager) *bus {
	t.Helper()
	socket := filepath.Join(t.TempDir(), "bus")
	l, err := net.Listen("unix", socket)
	must(t, err)
	t.Cleanup(func() { _ = l.Close() })
	go serveBus(t, l, m)
	b, err := dialBus(t.Context(), socket)
	must(t, err)
	t.Cleanup(func() { _ = b.Close() })
	return b
}

func TestBus(t *testing.T) {
	m := &manager{units: []busUnit{{Name: "a.service", Active: "active", Path: "/a", Job: 3, JobPath: "/job/3"}}}
	b := connect(t, m)
	got, err := b.list(t.Context(), "a*")
	if err != nil || !reflect.DeepEqual(got, []unit{{name: "a.service", state: "active", job: 3}}) {
		t.Fatal(got, err)
	}
	must(t, b.stop(t.Context(), "a.service"))
	must(t, b.start(t.Context(), "b.service", []string{"/bin/x", "node", "--worker=w"}))
	m.mu.Lock()
	defer m.mu.Unlock()
	calls := m.calls
	want := [][]any{{"list", []string{}, []string{"a*"}}, {"stop", "a.service", "replace"}}
	if len(calls) != 3 || !reflect.DeepEqual(calls[:2], want) || calls[2][1] != "b.service" || calls[2][2] != "fail" || calls[2][4] != 0 {
		t.Fatalf("%v", calls)
	}
	for _, p := range calls[2][3].([]busProperty) {
		if p.Name != "ExecStart" {
			continue
		}
		if s := p.Value.Signature().String(); s != "a(sasb)" {
			t.Errorf("ExecStart is %s", s)
		}
		if want := [][]any{{"/bin/x", []string{"/bin/x", "node", "--worker=w"}, false}}; !reflect.DeepEqual(p.Value.Value(), want) {
			t.Errorf("ExecStart %v, want %v", p.Value, want)
		}
	}

}

func TestBusErrors(t *testing.T) {
	m := &manager{fail: dbus.NewError("org.freedesktop.systemd1.NoSuchUnit", []any{"not loaded"})}
	b := connect(t, m)
	if err := b.stop(t.Context(), "a.service"); err != nil {
		t.Errorf("the stop of a unit that is gone: %v", err)
	}
	b = connect(t, &manager{fail: dbus.NewError("org.freedesktop.DBus.Error.AccessDenied", []any{"denied"})})
	wantError(t, b.stop(t.Context(), "a.service"), "denied")
	wantError(t, b.start(t.Context(), "b.service", []string{"/x"}), "denied")
	_, err := b.list(t.Context(), "a*")
	wantError(t, err, "denied")
}

func TestNoBus(t *testing.T) {
	_, err := dialBus(t.Context(), filepath.Join(t.TempDir(), "none"))
	wantError(t, err, "system bus")
}
