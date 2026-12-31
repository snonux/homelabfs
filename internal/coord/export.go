package coord

import (
	"context"
	"encoding/json"
	"fmt"

	clientv3 "go.etcd.io/etcd/client/v3"
)

// ExportFormat names what Export writes.
const ExportFormat = "homelabfs.coordination-export/1"

// Exported is what a daemon can read of a cluster in etcd, all at one revision. It is evidence of what etcd said as a snapshot set was packed.
// Nothing puts it back into an etcd: a volume goes back to a set by a rollback, which writes new records.
type Exported struct {
	Schema   string        `json:"schema"`
	Cluster  string        `json:"cluster"`
	Etcd     uint64        `json:"etcd"`
	Revision int64         `json:"revision"`
	Keys     []ExportedKey `json:"keys"`
}

// ExportedKey is one key of it.
type ExportedKey struct {
	Key            string `json:"key"`
	Value          []byte `json:"value"`
	CreateRevision int64  `json:"create_revision"`
	ModRevision    int64  `json:"mod_revision"`
}

// Export reads every key that Permissions gives to a daemon.
func Export(ctx context.Context, config EtcdConfig) (_ Exported, retErr error) {
	ranges, err := Permissions(config.Cluster, Daemon)
	if err != nil {
		return Exported{}, err
	}
	client, err := DialEtcd(ctx, config)
	if err != nil {
		return Exported{}, err
	}
	defer func() {
		if err := client.Close(); err != nil && retErr == nil {
			retErr = err
		}
	}()
	out := Exported{Schema: ExportFormat, Cluster: config.Cluster.String(), Keys: []ExportedKey{}}
	for _, r := range ranges {
		for key := r.Start; ; {
			options := []clientv3.OpOption{clientv3.WithLimit(1)} // a reply holds two values at most
			if r.End != "" {
				options = append(options, clientv3.WithRange(r.End))
			}
			if out.Revision != 0 {
				options = append(options, clientv3.WithRev(out.Revision))
			}
			got, err := exportOne(ctx, client, config, key, options)
			if err != nil {
				return Exported{}, err
			}
			if out.Revision == 0 {
				out.Etcd, out.Revision = got.Header.ClusterId, got.Header.Revision
			}
			if got.Header.ClusterId != out.Etcd {
				return Exported{}, fmt.Errorf("coordination: two etcds answer at these endpoints: %x and %x", out.Etcd, got.Header.ClusterId)
			}
			if len(got.Kvs) == 0 {
				break
			}
			kv := got.Kvs[0]
			out.Keys = append(out.Keys, ExportedKey{Key: string(kv.Key), Value: kv.Value, CreateRevision: kv.CreateRevision, ModRevision: kv.ModRevision})
			if !got.More || r.End == "" {
				break
			}
			key = string(kv.Key) + "\x00"
		}
	}
	return out, nil
}

func exportOne(ctx context.Context, client *clientv3.Client, config EtcdConfig, key string, options []clientv3.OpOption) (*clientv3.GetResponse, error) {
	ctx, cancel := context.WithTimeout(ctx, config.RequestTimeout)
	defer cancel()
	got, err := client.Get(ctx, key, options...)
	if err != nil {
		return nil, etcdError(err)
	}
	return got, nil
}

// Encode is the export as a file.
func (e Exported) Encode() ([]byte, error) { return json.Marshal(e) }
