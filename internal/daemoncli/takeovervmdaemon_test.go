package daemoncli

// The daemon of the takeover in VMs (task ad5; takeover_vms_linux_test.go): the start, the options and the end of
// replication-serve, and in it a client, as no NFS export goes with all_origin_takeover yet. It is a program of this test
// binary, which is built for FreeBSD.

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"log/slog"
	"net"
	"os"
	"os/signal"
	"path/filepath"
	"strconv"
	"sync"
	"syscall"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/normalnode"
	"git.buetow.org/homelabfs/internal/transport"
)

const (
	vmDaemon = "HFS_TAKEOVER_VM_DAEMON"
	vmCount  = "HFS_TAKEOVER_VM_FILES"
	vmClient = "HFS_TAKEOVER_VM_CLIENT" // the folder of the client, "" for a node without one

	vmPause = 100 * time.Millisecond
	vmPace  = 5 * time.Second // of a client with a steady pace
	vmReads = time.Minute     // for reads that a new session with A holds up
)

// vmFiles is how many files a client writes, one after the other. A file takes 1.4 KB of a volume of 64 KiB, so a test with many clients sets
// fewer, and its daemons get the number as vmCount.
var vmFiles = 8

func vmFile(client string, n int) string { return client + itoa(n%vmFiles) }

// vmWrite is write n of a client. All have one length, so none leaves a rest of another.
func vmWrite(client string, n int) string {
	return fmt.Sprintf("write %9d of the client at %s", n, client)
}

// TestTakeoverVMDaemon is replication-serve with its arguments behind "--", and with a client in it if vmClient is set.
func TestTakeoverVMDaemon(t *testing.T) {
	if os.Getenv(vmDaemon) == "" {
		t.Skip("only a helper")
	}
	opts := defaultServeOptions
	opts.unfinishedTakeover = true
	f := flag.NewFlagSet("replication-serve", flag.ExitOnError)
	config := f.String("config", "", "")
	f.StringVar(&opts.formationDir, "ordered-formation-dir", "", "")
	if err := f.Parse(flag.Args()); err != nil {
		t.Fatal(err)
	}
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGTERM)
	defer stop()
	c, err := withSockets(loadConfig(ctx, *config))
	if err != nil {
		t.Fatal(err)
	}
	dir := os.Getenv(vmClient)
	if dir != "" {
		delivery := &vmDelivery{dir: dir}
		opts.bulk = delivery.dial
		go delivery.ends(ctx)
	}
	serve, err := startReplicationServe(ctx, c, slog.New(slog.NewJSONHandler(os.Stderr, nil)), opts)
	if err != nil {
		t.Fatal(err)
	}
	if dir != "" {
		if vmFiles, err = strconv.Atoi(os.Getenv(vmCount)); err != nil {
			t.Fatal(err)
		}
		volume, err := fsapi.ParseUUID(c.VolumeID)
		if err != nil {
			t.Fatal(err)
		}
		x := &vmLoad{serve: serve, dir: dir, name: filepath.Base(dir), volume: volume}
		go x.writes(ctx)
		go x.answers(ctx)
		go x.rows(ctx)
		go x.shares(ctx)
	}
	if err := serve.run(ctx); err != nil {
		t.Fatal(err)
	}
}

// vmDelivery ends the delivery of this node's frames to both others once the file "no-delivery" is in dir. The sessions stay, so the clients
// here write on. Until then it changes nothing: a dial waits for no other one.
type vmDelivery struct {
	dir  string
	mu   sync.Mutex
	off  bool
	open []*transport.Conn
}

func (d *vmDelivery) dial(ctx context.Context, peer fsapi.UUID, dial normalnode.BulkDialer) (*transport.Conn, error) {
	conn, err := dial(ctx, peer)
	if err != nil {
		return nil, err
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.off {
		return nil, errors.Join(errors.New("no delivery in this test"), conn.Close())
	}
	d.open = append(d.open, conn)
	return conn, nil
}

func (d *vmDelivery) ends(ctx context.Context) {
	for ; ; vmBreath(ctx) {
		if _, err := os.Stat(d.dir + "/no-delivery"); err == nil {
			break
		} else if ctx.Err() != nil {
			return
		}
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	d.off = true
	for _, conn := range d.open {
		_ = conn.Close() // it may be closed already
	}
	fmt.Println("delivers nothing", filepath.Base(d.dir))
}

// vmLoad is a client. It says each write before it sends it (sent) and once it is confirmed (done), in lines of its own on the
// standard output, which the test keeps. The file "hold" in dir stops it. It reads what stands in the file "read".
type vmLoad struct {
	serve     *replicationServe
	dir, name string
	volume    fsapi.UUID
}

func (x *vmLoad) call(ctx context.Context, c fsapi.Command) (fsapi.Result, error) {
	c.Mount = x.volume
	request := fsapi.NewRequest(clientRoot)
	if err := x.serve.node.Client().Dispatch(ctx, request, c); err != nil {
		return fsapi.Result{}, err
	}
	r, err := request.Completion().Wait(ctx)
	if err == nil && r.Code != fsapi.OK {
		err = r.Code
	}
	return r, err
}

// shares does the calls of sharednames_test.go that come in lines of JSON over the socket "ask" in dir, those of each connection one after the other,
// and answers each with a line.
func (x *vmLoad) shares(ctx context.Context) {
	l, err := (&net.ListenConfig{}).Listen(ctx, "unix", x.dir+"/ask")
	if err != nil {
		fmt.Println("no ask:", err)
		return
	}
	go func() { <-ctx.Done(); _ = l.Close() }()
	client := &sharedNative{root: func() (fsapi.ObjectID, error) { return x.serve.node.Client().Root() }, call: x.call}
	for {
		conn, err := l.Accept()
		if err != nil {
			return
		}
		go func() {
			defer func() { _ = conn.Close() }()
			in, out := json.NewDecoder(conn), json.NewEncoder(conn)
			for {
				var c sharedCall
				if in.Decode(&c) != nil || out.Encode(client.does(ctx, c)) != nil {
					return
				}
			}
		}()
	}
}

func (x *vmLoad) writes(ctx context.Context) {
	objects := map[string]fsapi.ObjectID{}
	refused := ""
	for n := 0; ctx.Err() == nil; time.Sleep(vmPause) {
		if _, err := os.Stat(x.dir + "/hold"); err == nil {
			continue
		}
		name := vmFile(x.name, n)
		object, ok := objects[name]
		if !ok {
			var err error
			if object, err = x.make(ctx, name); err != nil {
				refused = x.tells(refused, err)
				continue
			}
			objects[name] = object
		}
		fmt.Println("sent", x.name, n)
		_, err := x.call(ctx, fsapi.Command{Operation: fsapi.Write, Object: object, Data: []byte(vmWrite(x.name, n))})
		if err == nil {
			fmt.Println("done", x.name, n)
			refused = ""
		} else {
			fmt.Println("ended", x.name, n) // with an error
			refused = x.tells(refused, err)
		}
		n++
		x.paces(ctx)
	}
}

// paces waits between two calls of a client if the file "pace" is there. Without it the clients write as fast as they can.
func (x *vmLoad) paces(ctx context.Context) {
	if _, err := os.Stat(x.dir + "/pace"); err != nil {
		return
	}
	select {
	case <-ctx.Done():
	case <-time.After(vmPace):
	}
}

// tells says each new reason once.
func (x *vmLoad) tells(before string, err error) string {
	if s := err.Error(); s != before {
		fmt.Println("refused", x.name, s)
	}
	return err.Error()
}

// make creates a file, or finds the one that an uncertain try made.
func (x *vmLoad) make(ctx context.Context, name string) (fsapi.ObjectID, error) {
	root, err := x.serve.node.Client().Root()
	if err != nil {
		return fsapi.ObjectID{}, err
	}
	r, err := x.call(ctx, createCommand(root, name))
	if errors.Is(err, fsapi.Exists) {
		r, err = x.call(ctx, fsapi.Command{Operation: fsapi.Lookup, Parent: root, Name: name, Unreferenced: true})
	}
	if err != nil {
		return fsapi.ObjectID{}, err
	}
	return r.Attr.Object, nil
}

// answers reads the files whose names stand in "read", a JSON list, and writes what they hold as "tree".
func (x *vmLoad) answers(ctx context.Context) {
	for ; ctx.Err() == nil; time.Sleep(vmPause) {
		raw, err := os.ReadFile(x.dir + "/read")
		if err != nil {
			continue
		}
		var names []string
		tree := map[string]string{}
		if err := json.Unmarshal(raw, &names); err != nil {
			tree["error"] = err.Error()
		}
		for end, n := time.Now().Add(vmReads), 0; n < len(names); n++ {
			name := names[n]
			if tree[name], err = x.reads(ctx, name); errors.Is(err, fsapi.Unavailable) && time.Now().Before(end) && ctx.Err() == nil {
				time.Sleep(vmPause) // a session with A began anew
				n--
				continue
			}
			if err != nil {
				tree[name] = "error: " + err.Error()
			}
		}
		raw, err = json.Marshal(tree)
		if err == nil {
			err = errors.Join(os.Remove(x.dir+"/read"), os.WriteFile(x.dir+"/tree.part", raw, 0o600), os.Rename(x.dir+"/tree.part", x.dir+"/tree"))
		}
		if err != nil {
			fmt.Println("no tree:", err)
		}
	}
}

func (x *vmLoad) reads(ctx context.Context, name string) (string, error) {
	root, err := x.serve.node.Client().Root()
	if err != nil {
		return "", err
	}
	r, err := x.call(ctx, fsapi.Command{Operation: fsapi.Lookup, Parent: root, Name: name, Unreferenced: true})
	if err != nil {
		return "", err
	}
	r, err = x.call(ctx, fsapi.Command{Operation: fsapi.Read, Object: r.Attr.Object, Size: 4096})
	return string(r.Data), err
}
