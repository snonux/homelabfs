package coord

import (
	"errors"
	"net"
	"testing"
	"time"
)

// refusedConn has an alert to read, or n bytes; its writes fail if broken.
type refusedConn struct {
	net.Conn
	broken bool
	n      int
	reads  int
	closed bool
	until  time.Time
}

func (c *refusedConn) Write(b []byte) (int, error) {
	if c.broken {
		return 0, errors.New("broken pipe")
	}
	return len(b), nil
}

func (c *refusedConn) Read([]byte) (int, error) {
	c.reads++
	if c.closed {
		return 0, net.ErrClosed
	}
	if c.n > 0 {
		return c.n, nil
	}
	return 0, &net.OpError{Op: "remote error", Err: errors.New("tls: unknown certificate authority")}
}

func (c *refusedConn) SetReadDeadline(t time.Time) error { c.until = t; return nil }
func (c *refusedConn) Close() error                      { c.closed = true; return nil }

// The library closes a connection when a write fails, also if it has not read yet that the
// member refused this node. The refusal is read then; any other Close reads nothing.
func TestCloseReadsARefusalFirst(t *testing.T) {
	const endpoint = "a:1"
	for name, c := range map[string]struct {
		conn    refusedConn
		read    bool // something was read before
		reads   int  // by Close
		refused bool
	}{
		"refused, a write failed":      {refusedConn{broken: true}, false, 1, true},
		"let in, a write failed":       {refusedConn{broken: true, n: 1}, false, 1, false},
		"let in and read, then broken": {refusedConn{broken: true, n: 1}, true, 0, false},
		"no write failed":              {refusedConn{}, false, 0, false},
	} {
		raw := &c.conn
		known := &refusals{endpoints: 1}
		conn := &notingConn{Conn: raw, refusals: known, endpoint: endpoint}
		if c.read {
			if _, err := conn.Read(make([]byte, 1)); err != nil {
				t.Fatal(err)
			}
			raw.reads = 0
		}
		if _, err := conn.Write([]byte{1}); (err != nil) != raw.broken {
			t.Fatal(err)
		}
		if err := conn.Close(); err != nil || !raw.closed || raw.reads != c.reads {
			t.Errorf("%s: %v, closed %v, %d reads", name, err, raw.closed, raw.reads)
		}
		if raw.reads > 0 && (raw.until.IsZero() || time.Until(raw.until) > lastRead) {
			t.Errorf("%s: a read without a bound", name)
		}
		if _, refused := known.by[endpoint]; refused != c.refused {
			t.Errorf("%s: refused %v", name, refused)
		}
	}
}
