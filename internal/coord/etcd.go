package coord

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"net/url"
	"os"
	"time"

	"git.buetow.org/homelabfs/internal/fsapi"
	"go.etcd.io/etcd/api/v3/v3rpc/rpctypes"
	clientv3 "go.etcd.io/etcd/client/v3"
	"go.uber.org/zap"
	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials"
)

// EtcdConfig binds a role to externally provisioned mutual-TLS credentials.
// The certificate CN must identify an etcd RBAC user with Permissions' ranges.
// CA/certificate/key files and their ancestors must be administratively private.
type EtcdConfig struct {
	Cluster                     fsapi.UUID
	Capability                  Capability
	Endpoints                   []string
	CAFile, CertFile, KeyFile   string
	DialTimeout, RequestTimeout time.Duration
	// Quiet drops the client library's own log lines, one or more for each
	// failed call, for a caller that calls without end and reports itself.
	Quiet bool
}

// Permission describes one etcd RBAC range. Empty End means one exact key;
// otherwise the range is [Start, End). Write permits both read and write.
type Permission struct {
	Start, End string
	Write      bool
}
type etcdBackend struct {
	client   *clientv3.Client
	timeout  time.Duration
	refusals *refusals // of a Quiet client, else empty
}

var _ backend = (*etcdBackend)(nil)

// NewEtcd opens an etcd v3 client with mandatory verified mutual TLS. There is
// no plaintext endpoint, system-CA fallback, password or skip-verification mode.
func NewEtcd(ctx context.Context, config EtcdConfig) (*Client, error) {
	if !config.Cluster.Valid() || config.Capability < Daemon || config.Capability > Operator || config.RequestTimeout <= 0 {
		return nil, fmt.Errorf("invalid etcd configuration")
	}
	refused := &refusals{}
	client, err := dialEtcd(ctx, config, refused)
	if err != nil {
		return nil, err
	}
	return &Client{store: &etcdBackend{client: client, timeout: config.RequestTimeout, refusals: refused}, cluster: config.Cluster, capability: config.Capability, prefix: keyPrefix(config.Cluster), close: client.Close}, nil
}

// NewEtcdMembers opens one client for each endpoint of config, under NewEtcd's
// rules, for a caller that says itself which member a read goes to: the client
// library sends a call to any member that it is connected to, and after an open
// that may be one alone for a while. The clients share what they note of refused
// TLS, so each reports a refusal as NewEtcd's one client of all of them does. No
// client waits for its connection. The caller closes each.
func NewEtcdMembers(ctx context.Context, config EtcdConfig) ([]*Client, error) {
	if !config.Cluster.Valid() || config.Capability < Daemon || config.Capability > Operator || config.RequestTimeout <= 0 {
		return nil, fmt.Errorf("invalid etcd configuration")
	}
	refused := &refusals{}
	if config.Quiet {
		hosts := map[string]bool{}
		for _, endpoint := range config.Endpoints {
			if u, err := url.Parse(endpoint); err == nil {
				hosts[u.Host] = true
			}
		}
		refused.endpoints = len(hosts) // before a connection can note anything
	}
	var members []*Client
	for _, endpoint := range config.Endpoints {
		one := config
		one.Endpoints = []string{endpoint}
		client, err := dialEtcd(ctx, one, refused)
		if err != nil {
			for _, m := range members {
				_ = m.Close()
			}
			return nil, err
		}
		members = append(members, &Client{store: &etcdBackend{client: client, timeout: config.RequestTimeout, refusals: refused}, cluster: config.Cluster, capability: config.Capability, prefix: keyPrefix(config.Cluster), close: client.Close})
	}
	if len(members) == 0 {
		return nil, fmt.Errorf("invalid etcd configuration")
	}
	return members, nil
}

// DialEtcd opens the bare client for a key range that is not coord's, such as
// the CSI claims (csirecord.NewEtcdClaims), under NewEtcd's transport rules. It
// does not wait for a connection. The caller closes it.
func DialEtcd(ctx context.Context, config EtcdConfig) (*clientv3.Client, error) {
	return dialEtcd(ctx, config, &refusals{})
}

func dialEtcd(ctx context.Context, config EtcdConfig, refused *refusals) (*clientv3.Client, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if len(config.Endpoints) == 0 || len(config.Endpoints) > 16 || config.DialTimeout <= 0 {
		return nil, fmt.Errorf("invalid etcd configuration")
	}
	for _, endpoint := range config.Endpoints {
		u, err := url.Parse(endpoint)
		if err != nil || u.Scheme != "https" || u.Hostname() == "" || u.User != nil || u.Path != "" || u.RawQuery != "" || u.Fragment != "" {
			return nil, fmt.Errorf("etcd endpoint must be an https authority")
		}
	}
	transport, err := loadTLS(config)
	if err != nil {
		return nil, err
	}
	settings := clientv3.Config{Context: ctx, Endpoints: config.Endpoints, TLS: transport, DialTimeout: config.DialTimeout, MaxCallRecvMsgSize: 2 * maxValueBytes, MaxCallSendMsgSize: maxValueBytes + 65536}
	if config.Quiet {
		hosts := map[string]bool{}
		for _, endpoint := range config.Endpoints {
			u, _ := url.Parse(endpoint) // parsed above
			hosts[u.Host] = true
		}
		if refused.endpoints == 0 { // else NewEtcdMembers', of all its clients
			refused.endpoints = len(hosts)
		}
		settings.Logger = zap.NewNop()
		settings.DialOptions = []grpc.DialOption{grpc.WithTransportCredentials(notingCredentials{credentials.NewTLS(transport), refused})}
	}
	client, err := clientv3.New(settings)
	if err != nil {
		return nil, fmt.Errorf("create etcd client: %w", err)
	}
	return client, nil
}

// Permissions returns minimal cluster-specific RBAC ranges for one principal.
// It describes provisioning only; this package never enables auth or grants roles.
func Permissions(cluster fsapi.UUID, capability Capability) ([]Permission, error) {
	if !cluster.Valid() || capability < Daemon || capability > Operator {
		return nil, ErrDenied
	}
	p := keyPrefix(cluster)
	policy := Permission{Start: p + "policy", Write: capability == Operator}
	grants, configurations := p+"grants/", p+"configurations/"
	out := []Permission{policy, {Start: grants, End: clientv3.GetPrefixRangeEnd(grants)}}
	// Closure transition keys: every role reads, only the controller writes.
	for _, name := range []string{"transitions/", "reservations/", "activations/", "withdrawals/"} {
		out = append(out, Permission{Start: p + name, End: clientv3.GetPrefixRangeEnd(p + name), Write: capability == Controller})
	}
	// The records of a rollback: the operator's alone. Its transactions write the controller's keys too, so they need a user
	// with both roles. The controller's certificate is on every node and gets nothing for it.
	if capability == Operator {
		for _, name := range []string{"losses/", "generations/"} {
			out = append(out, Permission{Start: p + name, End: clientv3.GetPrefixRangeEnd(p + name), Write: true})
		}
		out = append(out, Permission{Start: p + "loss-serial", Write: true})
	}
	if capability == Controller {
		out[1].Write = true
		out = append(out, Permission{Start: configurations, End: clientv3.GetPrefixRangeEnd(configurations), Write: true})
	}
	return out, nil
}

func (b *etcdBackend) get(ctx context.Context, key string) (value, error) {
	ctx, cancel := context.WithTimeout(ctx, b.timeout)
	defer cancel()
	response, err := b.client.Get(ctx, key)
	if err != nil {
		return value{}, b.refusals.everywhere(etcdError(err))
	}
	b.refusals.last.Store(nil)
	if len(response.Kvs) != 1 {
		return value{}, ErrNotFound
	}
	kv := response.Kvs[0]
	if len(kv.Value) > maxValueBytes {
		return value{}, fmt.Errorf("oversized stored coordination value")
	}
	return value{bytes: kv.Value, revision: kv.ModRevision, observed: response.Header.Revision}, nil
}

// read is one transaction of reads only: the client library sends it once and,
// unlike a plain read, does not repeat it until the timeout.
func (b *etcdBackend) read(ctx context.Context, local bool, keys ...string) ([]value, error) {
	ctx, cancel := context.WithTimeout(ctx, b.timeout)
	defer cancel()
	var options []clientv3.OpOption
	if local {
		options = append(options, clientv3.WithSerializable())
	}
	operations := make([]clientv3.Op, 0, len(keys))
	for _, key := range keys {
		operations = append(operations, clientv3.OpGet(key, options...))
	}
	response, err := b.client.Txn(ctx).Then(operations...).Commit()
	if err != nil {
		return nil, b.refusals.with(etcdError(err))
	}
	b.refusals.last.Store(nil)
	if len(response.Responses) != len(keys) {
		return nil, fmt.Errorf("incomplete coordination read")
	}
	out := make([]value, len(keys))
	for i, r := range response.Responses {
		out[i].cluster, out[i].observed = response.Header.ClusterId, response.Header.Revision
		kvs := r.GetResponseRange().GetKvs()
		if len(kvs) == 0 {
			continue
		}
		if len(kvs[0].Value) > maxValueBytes {
			return nil, fmt.Errorf("oversized stored coordination value")
		}
		out[i] = value{bytes: kvs[0].Value, revision: kvs[0].ModRevision, observed: response.Header.Revision, cluster: response.Header.ClusterId}
	}
	return out, nil
}

func (b *etcdBackend) commit(ctx context.Context, checks []condition, updates []update) (int64, error) {
	ctx, cancel := context.WithTimeout(ctx, b.timeout)
	defer cancel()
	comparisons := make([]clientv3.Cmp, 0, len(checks))
	for _, check := range checks {
		comparisons = append(comparisons, clientv3.Compare(clientv3.ModRevision(check.key), "=", check.revision))
	}
	operations := make([]clientv3.Op, 0, len(updates))
	for _, update := range updates {
		operations = append(operations, clientv3.OpPut(update.key, string(update.bytes)))
	}
	response, err := b.client.Txn(ctx).If(comparisons...).Then(operations...).Commit()
	if err != nil {
		return 0, etcdError(err)
	}
	if !response.Succeeded {
		return 0, ErrConflict
	}
	return response.Header.Revision, nil
}

func (b *etcdBackend) watch(ctx context.Context, key string, after int64) (<-chan change, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	ctx, cancel := context.WithCancel(ctx)
	out := make(chan change)
	go func() {
		defer close(out)
		defer cancel()
		ticker := time.NewTicker(b.timeout)
		defer ticker.Stop()
		created := make(chan clientv3.WatchChan, 1)
		go func() { created <- b.client.Watch(clientv3.WithRequireLeader(ctx), key, clientv3.WithRev(after+1)) }()
		var stream clientv3.WatchChan
		for {
			select {
			case <-ctx.Done():
				return
			case stream = <-created:
				created = nil
			case <-ticker.C:
				// The etcd watch library retries recoverable disconnects indefinitely.
				// An independent quorum-backed read makes connectivity loss observable.
				if _, err := b.get(ctx, key); err != nil {
					sendChange(ctx, out, change{err: err})
					return
				}
			case response, ok := <-stream:
				if !ok {
					if ctx.Err() == nil {
						sendChange(ctx, out, change{err: ErrUnavailable})
					}
					return
				}
				if response.CompactRevision != 0 {
					sendChange(ctx, out, change{err: ErrCompacted})
					return
				}
				if err := response.Err(); err != nil {
					sendChange(ctx, out, change{err: etcdError(err)})
					return
				}
				for _, event := range response.Events {
					if event.Type != clientv3.EventTypePut {
						sendChange(ctx, out, change{err: fmt.Errorf("policy deleted: %w", ErrDenied)})
						return
					}
					if !sendChange(ctx, out, change{value: value{bytes: event.Kv.Value, revision: event.Kv.ModRevision}}) {
						return
					}
				}
			}
		}
	}()
	return out, nil
}

func loadTLS(config EtcdConfig) (*tls.Config, error) {
	data, err := os.ReadFile(config.CAFile)
	if err != nil {
		return nil, fmt.Errorf("read etcd trust roots: %w", err)
	}
	roots := x509.NewCertPool()
	if !roots.AppendCertsFromPEM(data) {
		return nil, fmt.Errorf("invalid etcd trust roots")
	}
	cert, err := tls.LoadX509KeyPair(config.CertFile, config.KeyFile)
	if err != nil {
		return nil, fmt.Errorf("load etcd client identity: %w", err)
	}
	leaf, err := x509.ParseCertificate(cert.Certificate[0])
	if err != nil || leaf.Subject.CommonName == "" {
		return nil, fmt.Errorf("etcd client certificate requires RBAC user CN")
	}
	return &tls.Config{RootCAs: roots, Certificates: []tls.Certificate{cert}, MinVersion: tls.VersionTLS13}, nil
}

func keyPrefix(cluster fsapi.UUID) string { return "/homelabfs/v1/clusters/" + cluster.String() + "/" }

func etcdError(err error) error {
	// A watch that etcd refuses at its beginning has only the text of the denial.
	denied := errors.Is(err, rpctypes.ErrPermissionDenied) || err.Error() == rpctypes.ErrGRPCPermissionDenied.Error()
	if denied || errors.Is(err, rpctypes.ErrAuthFailed) {
		return fmt.Errorf("%w: %w", ErrDenied, err)
	}
	if errors.Is(err, context.Canceled) {
		return err
	}
	return fmt.Errorf("%w: %w", ErrUnavailable, err)
}

func sendChange(ctx context.Context, out chan<- change, change change) bool {
	select {
	case out <- change:
		return true
	case <-ctx.Done():
		return false
	}
}
