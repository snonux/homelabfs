package daemoncli

// The controller's own rights in etcd (ad5, T9d; docs/spec/Takeover/18-building-the-controller.md, "9d,
// the rights"): the keys of a second certificate, and the client that a command opens with it. The
// client of the daemon itself keeps the rights of a daemon, which may write nothing. What begins
// a command is in takeovercontrol.go.

import (
	"context"
	"crypto"
	"crypto/tls"
	"crypto/x509"
	"encoding/pem"
	"errors"
	"fmt"
	"os"
	"time"

	"git.buetow.org/homelabfs/internal/coord"
	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/recovery/takeover"
)

const (
	takeoverCertField = "all_origin_takeover_etcd_cert"
	takeoverKeyField  = "all_origin_takeover_etcd_key"
)

// checkTakeoverRights refuses half a pair, a pair without all_origin_takeover, and the certificate of
// the daemon. Status admission (statusOnly) opens no file.
func checkTakeoverRights(c Config, statusOnly bool) error {
	cert, key := c.AllOriginTakeoverEtcdCert, c.AllOriginTakeoverEtcdKey
	switch {
	case cert == "" && key == "":
		return nil
	case !c.AllOriginTakeover:
		return fmt.Errorf("%s and %s require all_origin_takeover", takeoverCertField, takeoverKeyField)
	case cert == "" || key == "":
		return fmt.Errorf("%s and %s go together", takeoverCertField, takeoverKeyField)
	case cert == c.AllOriginEtcdCert || key == c.AllOriginEtcdKey:
		return errors.New(sameAsDaemon)
	}
	for _, file := range [][2]string{{takeoverCertField, cert}, {takeoverKeyField, key}} {
		if err := checkKeyPath(c, file[0], file[1]); err != nil {
			return err
		}
	}
	if statusOnly {
		return nil
	}
	return checkTakeoverCertificate(c)
}

const sameAsDaemon = takeoverCertField + " and " + takeoverKeyField + " must be of another etcd user than all_origin_etcd_cert, with a key of its own: the daemon itself may write nothing in etcd"

// checkTakeoverCertificate compares what is in the files, as a copy has another name. The user of
// etcd is the common name, and two certificates of one user have the same rights. It does not look at
// the dates: a certificate that expired must not keep a node from its start.
func checkTakeoverCertificate(c Config) error {
	if err := checkPrivateKeyFile(takeoverKeyField, c.AllOriginTakeoverEtcdKey); err != nil {
		return err
	}
	pair, err := tls.LoadX509KeyPair(c.AllOriginTakeoverEtcdCert, c.AllOriginTakeoverEtcdKey)
	if err != nil {
		return fmt.Errorf("%s and %s: %w", takeoverCertField, takeoverKeyField, err)
	}
	own, err := x509.ParseCertificate(pair.Certificate[0])
	if err != nil {
		return fmt.Errorf("%s: %w", takeoverCertField, err)
	}
	if own.Subject.CommonName == "" {
		return fmt.Errorf("%s names no etcd user: its common name is empty", takeoverCertField)
	}
	daemon, err := clientCertificate(c.AllOriginEtcdCert)
	if err != nil {
		return fmt.Errorf("all_origin_etcd_cert, to compare with %s: %w", takeoverCertField, err)
	}
	key, ok := own.PublicKey.(interface{ Equal(x crypto.PublicKey) bool })
	if !ok || key.Equal(daemon.PublicKey) || own.Subject.CommonName == daemon.Subject.CommonName {
		return errors.New(sameAsDaemon)
	}
	return nil
}

// clientCertificate is the certificate that TLS shows from the file: the first one in it.
func clientCertificate(name string) (*x509.Certificate, error) {
	raw, err := os.ReadFile(name)
	if err != nil {
		return nil, err
	}
	for block, rest := pem.Decode(raw); block != nil; block, rest = pem.Decode(rest) {
		if block.Type == "CERTIFICATE" {
			return x509.ParseCertificate(block.Bytes)
		}
	}
	return nil, fmt.Errorf("%s holds no certificate", name)
}

// takeoverRights is what the Controller of this launch has as etcd. It opens nothing. There is one for
// a launch, as there is one Controller.
func takeoverRights(c Config, cluster fsapi.UUID, timeout time.Duration) *takeover.Rights {
	return takeover.NewRights(func(ctx context.Context) (takeover.RightsClient, error) {
		return openController(ctx, c, cluster, timeout)
	})
}

// openController opens the client for one command. The files are read and compared again: a person can have
// replaced them since the start.
func openController(ctx context.Context, c Config, cluster fsapi.UUID, timeout time.Duration) (*controllerEtcd, error) {
	if c.AllOriginTakeoverEtcdCert == "" || c.AllOriginTakeoverEtcdKey == "" {
		return nil, fmt.Errorf("the configuration has no %s and %s", takeoverCertField, takeoverKeyField)
	}
	config := etcdConfig(c, cluster, timeout)
	config.Quiet = true // an attempt repeats its calls and reports itself
	daemon, err := coord.NewEtcd(ctx, config)
	if err != nil {
		return nil, fmt.Errorf("the certificate of this daemon: %w", err)
	}
	config = controllerConfig(c, cluster, timeout)
	g := &reopeningGrants{open: func() (grantClient, error) {
		if err := checkTakeoverCertificate(c); err != nil {
			return nil, err
		}
		return coord.NewEtcd(ctx, config)
	}}
	if g.client, err = g.open(); err != nil {
		return nil, errors.Join(err, daemon.Close())
	}
	return &controllerEtcd{g, daemon}, nil
}

// controllerConfig is etcdConfig with the certificate of the controller. An attempt and the gate repeat their calls
// and report themselves, so the client is quiet.
func controllerConfig(c Config, cluster fsapi.UUID, timeout time.Duration) coord.EtcdConfig {
	config := etcdConfig(c, cluster, timeout)
	config.Quiet, config.Capability = true, coord.Controller
	config.CertFile, config.KeyFile = c.AllOriginTakeoverEtcdCert, c.AllOriginTakeoverEtcdKey
	return config
}

// controllerEtcd is a client with the controller's rights that is opened anew after a call that etcd did not
// answer, as that of the daemon: an attempt that has stopped nodes must not miss an etcd that is back.
// No call is repeated by it.
type controllerEtcd struct {
	*reopeningGrants
	daemon *coord.Client // with the certificate of the daemon, only for CheckController
}

var _ takeover.RightsClient = (*controllerEtcd)(nil)

func (e *controllerEtcd) Close() error {
	return errors.Join(e.reopeningGrants.Close(), e.daemon.Close())
}

func asController[T any](ctx context.Context, e *controllerEtcd, call func(takeover.RightsClient) (T, error)) (T, error) {
	return readReopening(ctx, e.reopeningGrants, func(c grantClient) (T, error) {
		client, ok := c.(takeover.RightsClient)
		if !ok {
			var none T
			return none, coord.ErrDenied
		}
		return call(client)
	})
}

func (e *controllerEtcd) GetPolicy(ctx context.Context) (coord.Snapshot, error) {
	return asController(ctx, e, func(c takeover.RightsClient) (coord.Snapshot, error) { return c.GetPolicy(ctx) })
}

func (e *controllerEtcd) Observe(ctx context.Context, volume fsapi.UUID) (coord.Observation, error) {
	return asController(ctx, e, func(c takeover.RightsClient) (coord.Observation, error) { return c.Observe(ctx, volume) })
}

func (e *controllerEtcd) Reserve(ctx context.Context, q coord.ReserveRequest) (coord.AttemptRecord, error) {
	return asController(ctx, e, func(c takeover.RightsClient) (coord.AttemptRecord, error) { return c.Reserve(ctx, q) })
}

func (e *controllerEtcd) Activate(ctx context.Context, q coord.ActivateRequest) (coord.ActivatedClosure, error) {
	return asController(ctx, e, func(c takeover.RightsClient) (coord.ActivatedClosure, error) { return c.Activate(ctx, q) })
}

// CheckController asks for the rights of the controller, and that etcd refuses them to the certificate of the daemon. The
// configuration compares the two only by their names, and etcd can give both users the same role.
func (e *controllerEtcd) CheckController(ctx context.Context, volume fsapi.UUID) error {
	_, err := asController(ctx, e, func(c takeover.RightsClient) (struct{}, error) { return struct{}{}, c.CheckController(ctx, volume) })
	if err != nil {
		return err
	}
	if err := e.daemon.CheckWritesNothing(ctx, volume); err != nil {
		return fmt.Errorf("all_origin_etcd_cert: %w", err)
	}
	return nil
}
