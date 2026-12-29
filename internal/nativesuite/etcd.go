package nativesuite

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"time"

	"go.etcd.io/etcd/client/pkg/v3/transport"
	clientv3 "go.etcd.io/etcd/client/v3"
	"go.etcd.io/etcd/server/v3/embed"
)

// Etcd runs this node's member of the run's own three-member cluster until ctx
// ends. No etcd package for FreeBSD is in the lab bundle, so the library of
// go.mod is the server. Clients and members need a certificate of the run's CA.
func (g Guest) Etcd(ctx context.Context) error {
	here := func(port int) []url.URL {
		return []url.URL{{Scheme: "https", Host: fmt.Sprintf("%s:%d", g.Nodes[g.Self].Main, port)}}
	}
	c := embed.NewConfig()
	c.Name, c.Dir = memberName(g.Self), filepath.Join(g.Root, "etcd")
	c.Logger, c.LogLevel, c.LogOutputs = "zap", "warn", []string{"stderr"}
	c.ListenClientUrls, c.ListenPeerUrls = here(g.EtcdClient), here(g.EtcdPeer)
	c.AdvertiseClientUrls, c.AdvertisePeerUrls = c.ListenClientUrls, c.ListenPeerUrls
	c.InitialClusterToken, c.InitialCluster = g.Run, ""
	for n, v := range g.Nodes {
		if n > 0 {
			c.InitialCluster += ","
		}
		c.InitialCluster += fmt.Sprintf("%s=https://%s:%d", memberName(n), v.Main, g.EtcdPeer)
	}
	c.ClientTLSInfo = transport.TLSInfo{CertFile: g.conf("etcd.crt"), KeyFile: g.conf("etcd.key"), TrustedCAFile: g.conf("ca.crt"), ClientCertAuth: true, MinVersion: tls.VersionTLS13}
	c.PeerTLSInfo = c.ClientTLSInfo
	server, err := embed.StartEtcd(c)
	if err != nil {
		return err
	}
	defer server.Close()
	select {
	case <-ctx.Done():
		return nil
	case err := <-server.Err():
		return err
	case <-server.Server.StopNotify():
		return errors.New("etcd stopped by itself")
	}
}

func memberName(n int) string { return fmt.Sprintf("node%d", n) }

// EtcdLook is one line of etcd.jsonl: which member led, and whether a write and
// a linearizable read of all earlier writes succeeded. Lost names keys that a
// good read did not return.
type EtcdLook struct {
	T      time.Time `json:"t"`
	Stage  string    `json:"stage"`
	Leader int       `json:"leader"` // -1: none known
	OK     bool      `json:"ok"`
	Keys   int       `json:"keys"`
	Lost   []string  `json:"lost,omitempty"`
	Err    string    `json:"err,omitempty"`
}

func (g Guest) etcdClient(ctx context.Context) (*clientv3.Client, error) {
	cert, err := tls.LoadX509KeyPair(g.conf("daemon.crt"), g.conf("daemon.key"))
	if err != nil {
		return nil, err
	}
	ca, err := os.ReadFile(g.conf("ca.crt"))
	if err != nil {
		return nil, err
	}
	roots := x509.NewCertPool()
	roots.AppendCertsFromPEM(ca)
	return clientv3.New(clientv3.Config{Context: ctx, Endpoints: g.etcdEndpoints(), DialTimeout: 5 * time.Second,
		TLS: &tls.Config{RootCAs: roots, Certificates: []tls.Certificate{cert}, MinVersion: tls.VersionTLS13}})
}

// etcdTry bounds one write and read.
const etcdTry = 8 * time.Second

// EtcdCheck writes one more key and reads all of them back, again and again until
// it succeeds or ctx ends. With once it tries one time. The result is a line of
// etcd.jsonl. It uses keys of its own, outside homelabfs's.
func (g Guest) EtcdCheck(ctx context.Context, part, stage string, once bool) (EtcdLook, error) {
	name := filepath.Join(g.partDir(part), "etcd.jsonl")
	before, err := readLines[EtcdLook](name)
	if err != nil {
		return EtcdLook{}, err
	}
	client, err := g.etcdClient(ctx)
	if err != nil {
		return EtcdLook{}, err
	}
	defer func() { _ = client.Close() }()
	keys := 0
	for _, l := range before {
		keys = max(keys, l.Keys)
	}
	var l EtcdLook
	for {
		l = g.etcdTry(client, stage, keys)
		if l.OK || once || ctx.Err() != nil {
			break
		}
		pause(ctx, 500*time.Millisecond)
	}
	return l, appendLine(name, l)
}

func (g Guest) etcdTry(client *clientv3.Client, stage string, keys int) EtcdLook {
	// Not the caller's context: its end must not look like a failed try.
	ctx, cancel := context.WithTimeout(context.Background(), etcdTry)
	defer cancel()
	l := EtcdLook{T: time.Now().UTC(), Stage: stage, Leader: g.leader(client), Keys: keys}
	prefix := "/hfs-native/" + g.Run + "/"
	if _, err := client.Put(ctx, fmt.Sprintf("%s%04d", prefix, keys), stage); err != nil {
		l.Err = err.Error()
		return l
	}
	l.Keys++
	r, err := client.Get(ctx, prefix, clientv3.WithPrefix(), clientv3.WithKeysOnly())
	if err != nil {
		l.Err = err.Error()
		return l
	}
	seen := map[string]bool{}
	for _, kv := range r.Kvs {
		seen[string(kv.Key)] = true
	}
	for n := range l.Keys {
		if key := fmt.Sprintf("%s%04d", prefix, n); !seen[key] {
			l.Lost = append(l.Lost, key)
		}
	}
	l.OK = len(l.Lost) == 0
	return l
}

// leader asks each member in turn; one that is down costs at most a second.
func (g Guest) leader(client *clientv3.Client) int {
	members := map[uint64]int{}
	found := uint64(0)
	for n, endpoint := range g.etcdEndpoints() {
		ctx, cancel := context.WithTimeout(context.Background(), time.Second)
		s, err := client.Status(ctx, endpoint)
		cancel()
		if err != nil {
			continue
		}
		members[s.Header.MemberId] = n
		if s.Leader != 0 {
			found = s.Leader
		}
	}
	if n, ok := members[found]; ok && found != 0 {
		return n
	}
	return -1
}
