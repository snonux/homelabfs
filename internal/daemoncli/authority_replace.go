package daemoncli

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"

	"git.buetow.org/homelabfs/internal/cluster"
	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/normalnode"
)

// authorityReplaceOn switches the command authority-replace on. It is off, and only tests
// turn it on: a daemon of today refuses every authority over the data of another one, so
// a replaced file would only keep the node from starting. The key for runs turns it on
// (docs/spec/Transactions/06-one-order-joining.md, item 8, 4d-6).
var authorityReplaceOn = false

// runAuthorityReplace is "authority-replace --config FILE --authority SRC --cluster UUID
// --replaces HASH": the operator's command for a new authority with another B, which no
// transition makes by itself (Transactions part 6, item 3). It replaces the installed
// authority file by the canonical NormalAuthority in SRC if that follows the installed
// one, whose hash the operator states, and keeps the replaced one beside it
// (normalnode.ReplaceAuthorityFile). Like authority-install it runs offline, contacts no
// daemon, and looks at SRC, the cluster, the node and the volume in the same way. It does
// not look for earlier data: the successor is installed over it, by the node's next start,
// which decides from the disks or refuses.
//
// It holds the node's lifetime lock meanwhile and refuses beside a running daemon, which
// would go on under the replaced authority, and beside another such command (R3).
func runAuthorityReplace(ctx context.Context, args []string, output, stderr io.Writer) (retErr error) {
	if !authorityReplaceOn {
		return fmt.Errorf("authority-replace is switched off: replacing an installed authority needs the key for runs, which is not built")
	}
	config, source, want, old, err := replaceArguments(args, stderr)
	if err != nil {
		return err
	}
	c, err := loadConfig(ctx, config)
	if err != nil {
		return err
	}
	if !c.AllOrigin {
		return fmt.Errorf("authority-replace requires all_origin (the all-origin wiring is off by default)")
	}
	a, err := readAuthority(source)
	if err == nil && a.Cluster != want {
		err = fmt.Errorf("authority names cluster %s, not %s", a.Cluster, want)
	}
	if err == nil {
		err = checkAuthorityNode(c, a)
	}
	if err != nil {
		return err
	}
	node, err := fsapi.ParseUUID(c.NodeID)
	if err != nil {
		return err
	}
	lock, err := cluster.HoldNode(c.ControlDir, node)
	if err != nil {
		return fmt.Errorf("authority-replace needs a stopped daemon: %w", err)
	}
	defer func() { retErr = errors.Join(retErr, lock.Close()) }()
	kept, err := normalnode.ReplaceAuthorityFile(c.AllOriginAuthority, old, a)
	if err != nil {
		return err
	}
	hash, err := record.NormalAuthorityHash(a)
	if err != nil {
		return err
	}
	return json.NewEncoder(output).Encode(map[string]string{"installed": c.AllOriginAuthority, "authority_hash": hex.EncodeToString(hash[:]), "replaced_kept": kept})
}

// replaceArguments reads the arguments of authority-replace: the configuration, the source
// of the successor, the cluster, and the hash of the authority to replace.
func replaceArguments(args []string, stderr io.Writer) (config, source string, cluster fsapi.UUID, old record.Hash, err error) {
	f := flag.NewFlagSet("authority-replace", flag.ContinueOnError)
	f.SetOutput(stderr)
	f.StringVar(&config, "config", "", "private version 1 JSON configuration file with all_origin set")
	f.StringVar(&source, "authority", "", "file holding the canonical NormalAuthority that follows the installed one")
	clusterID := f.String("cluster", "", "UUID of the static cluster the authority must name")
	replaces := f.String("replaces", "", "hash of the installed authority to replace, 64 hex digits")
	if err := f.Parse(args); err != nil {
		return "", "", cluster, old, err
	}
	if config == "" || source == "" || *clusterID == "" || *replaces == "" || f.NArg() != 0 {
		return "", "", cluster, old, fmt.Errorf("authority-replace requires --config FILE --authority FILE --cluster UUID --replaces HASH and no positional arguments")
	}
	if cluster, err = fsapi.ParseUUID(*clusterID); err != nil {
		return "", "", cluster, old, fmt.Errorf("authority-replace --cluster: %w", err)
	}
	raw, err := hex.DecodeString(*replaces)
	if err != nil || len(raw) != len(old) {
		return "", "", cluster, old, fmt.Errorf("authority-replace --replaces: not a hash of %d hex digits", 2*len(old))
	}
	copy(old[:], raw)
	return config, source, cluster, old, nil
}
