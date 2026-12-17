package nfsfront

import "testing"

// TestOwnerCheckCatchesPlantedCloses (task 7z4, NFS4 review round 4 item 1):
// the owner check must not be fooled. Each planted file closes, shuts down
// or ends a served connection outside its owner and must be reported; the
// planted listener and file closes must not.
func TestOwnerCheckCatchesPlantedCloses(t *testing.T) {
	o := newOwnerCheck(t)
	base, _ := o.violations(t, nil)
	if len(base) != 0 {
		t.Fatal("the package itself breaks the owner rule:", base)
	}
	for _, p := range ownerPlants {
		t.Run(p.name, func(t *testing.T) {
			v, _ := o.violations(t, map[string]string{"planted_owner.go": "package nfsfront\n" + p.src})
			if p.allowed && len(v) != 0 {
				t.Fatal("an allowed close was reported:", v)
			}
			if !p.allowed && len(v) == 0 {
				t.Fatal("a close outside the owner was not reported")
			}
		})
	}
}

// ownerPlants are the review's planted files, plus closes that stay allowed.
var ownerPlants = []struct {
	name    string
	allowed bool
	src     string
}{
	{"embedded net.Conn", false, `import "net"
type plantWrap struct{ net.Conn }
func plant(c *served) { _ = plantWrap{c.conn}.Close() }`},
	{"method value", false, `func plant(c *served) { f := c.conn.Close; _ = f() }`},
	{"io.Closer variable", false, `import "io"
func plant(c *served) { var cl io.Closer = c.conn; _ = cl.Close() }`},
	{"CloseWrite assertion", false, `func plant(c *served) { _ = c.conn.(interface{ CloseWrite() error }).CloseWrite() }`},
	{"served.close from another file", false, `func plant(c *served) { c.close(closeReset) }`},
	{"served.close method value", false, `func plant(c *served) { f := c.close; f(closeReset) }`},
	{"endConn from another goroutine", false, `func (s *Server) plant(c *served) { go s.endConn(c, connTrace{}, nil) }`},
	{"serveConn not on its own goroutine", false, `func (s *Server) plant(c *served) { s.serveConn(c) }`},
	{"syscall.Shutdown on the raw fd", false, `import "syscall"
func plant(c *served) {
	raw, _ := c.conn.(syscall.Conn).SyscallConn()
	_ = raw.Control(func(fd uintptr) { _ = syscall.Shutdown(int(fd), syscall.SHUT_RDWR) })
}`},
	{"unix.Close on the raw fd", false, `import ("syscall"; "golang.org/x/sys/unix")
func plant(c *served) {
	raw, _ := c.conn.(syscall.Conn).SyscallConn()
	_ = raw.Control(func(fd uintptr) { _ = unix.Close(int(fd)) })
}`},
	{"listener close", true, `import "net"
func plant(l net.Listener) { _ = l.Close() }`},
	{"file close", true, `import "os"
func plant(f *os.File) { _ = f.Close() }`},
}
