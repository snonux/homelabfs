package daemoncli

import (
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
)

// Without all_origin_transactions (r15) no daemon knows the transaction request kinds. Real daemons, with no
// optional key and with every one that three daemons on loopback can have
// together, still offer and negotiate the descriptor of the software before,
// and an ask does not leave the node. The keys left out need a coordination
// service, an emergency binding or a formation; for them, and for any other,
// TestOnlyTheKeyOffersTransactions shows that nothing offers the kinds.
func TestTransactionWireChangesNoDaemon(t *testing.T) {
	const descriptor = "HFSNCAP\x00\x00\x03\x00\x03\x00\x03\x00\x03\x00\x00\x00\x00\x00\x00\x00\x03"
	for name, set := range map[string]func(*Config){
		"no optional key": func(*Config) {},
		"client path": func(c *Config) {
			withRetention(c)
			c.AllOriginClientIO, c.AllOriginCheckpoints, c.AllOriginRetirement = true, true, true
			c.AllOriginPlacement, c.AllOriginAcceptLoss, c.Metrics = true, true, true
		},
		"snapshot gate": func(c *Config) {
			withRetention(c)
			c.AllOriginSnapshotHolder, c.AllOriginPlacement = testHolder, true
		},
	} {
		t.Run(name, func(t *testing.T) {
			s := &catchUpCluster{serveCluster: newServeCluster(t)}
			for m := range s.configs {
				set(&s.configs[m])
				writeAllOrigin(t, configName(s.configs[m]), s.configs[m])
			}
			s.published = true // an A that published closes with Busy
			s.start(retentionServeOptions)
			auth := s.install(0, 1)
			s.await("three daemons READY", s.allReady)
			for m, serve := range s.serves {
				if got, err := serve.node.Replication().Authorizer().Advertise(); err != nil || string(got) != descriptor {
					t.Fatalf("daemon %d offers %x: %v", m, got, err)
				}
			}
			c := s.serves[2].node
			session, ok := c.Replication().SessionWith(auth.Sequencer.Node)
			if !ok {
				t.Fatal("C has no session with A")
			}
			hash, err := record.NormalAuthorityHash(auth)
			if err != nil {
				t.Fatal(err)
			}
			id := c.Identity()
			h := record.ControlHeader{Authority: hash, Closure: auth.Closure, Sender: record.Launch{Node: id.Node, Incarnation: id.Incarnation}, Receiver: auth.Sequencer, Session: session}
			request := record.RequestID{Session: fsapi.SessionID{Principal: record.Principal{Realm: uuidN(21), Subject: "u"}, Anchor: uuidN(7), Nonce: uuidN(22)}, Number: 1}
			err = c.Carrier().Control(t.Context(), auth.Sequencer, record.NormalControl{Header: h, Payload: record.TransactionStatus{Ask: uuidN(23), ID: request}})
			if err == nil || !strings.Contains(err.Error(), "not negotiated") {
				t.Fatalf("an ask: %v", err)
			}
			if now, ok := c.Replication().SessionWith(auth.Sequencer.Node); !ok || now != session {
				t.Fatal("the refused ask ended the session")
			}
		})
	}
}

// One place calls the switch that offers the kinds, and only for all_origin_transactions
// (normalnode, startTransactions).
func TestOnlyTheKeyOffersTransactions(t *testing.T) {
	root := filepath.Join("..", "..")
	files, offers := 0, 0
	for _, dir := range []string{"cmd", "internal"} {
		err := filepath.WalkDir(filepath.Join(root, dir), func(name string, d fs.DirEntry, err error) error {
			if err != nil || d.IsDir() || !strings.HasSuffix(name, ".go") || strings.HasSuffix(name, "_test.go") {
				return err
			}
			raw, err := os.ReadFile(name)
			if err != nil {
				return err
			}
			files++
			if strings.Contains(string(raw), ".AdmitTransactionRequests(") || strings.Contains(string(raw), ".AdmitOneOrder(") {
				if filepath.ToSlash(name) != "../../internal/normalnode/run_key.go" {
					t.Errorf("%s offers the transaction kinds", name)
				}
				offers++
			}
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	if files < 100 || offers != 1 {
		t.Fatalf("looked at %d files, %d offer them", files, offers)
	}
}
