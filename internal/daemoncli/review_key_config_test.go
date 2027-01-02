package daemoncli

import (
	"reflect"
	"slices"
	"strings"
	"testing"

	"git.buetow.org/homelabfs/internal/fsapi"
)

// Each key that the check of the key takes beside it. A new key has to be judged here, and the ones that need another key which
// is excluded are named with it.
func TestReviewKeyTakesOnlyTheseKeys(t *testing.T) {
	good := newServeCluster(t).configs[0]
	withTransactions(&good)
	want := []string{
		"all_origin_admin", "all_origin_admin_policy", "all_origin_admin_recovery_dir", "all_origin_authority", "all_origin_cluster", "all_origin_port", "all_origin",
		"all_origin_client_io", "all_origin_retention", "all_origin_transactions", "all_origin_promises", "all_origin_promise_generation", "all_origin_readiness",
		"all_origin_etcd_ca", "all_origin_etcd_cert", "all_origin_etcd_key", "all_origin_etcd_endpoints", "all_origin_etcd_watch",
		"all_origin_replication_interface", "all_origin_security_log", "metrics",
		"all_origin_takeover", // with readiness and etcd
		"all_origin_nameless_end",
		"all_origin_snapshot_holder", "all_origin_restored",
		// they need another key
		"all_origin_emergency_boot_gate", "all_origin_emergency_control", "all_origin_emergency_launch_id", "all_origin_emergency_apply", // all_origin_emergency
		"all_origin_snapshot_signer",                                    // all_origin_snapshot_holder
		"all_origin_replica_resync",                                     // all_origin_retirement
		"all_origin_nfs_lab_mount",                                      // all_origin_nfs_lab
		"all_origin_etcd_gate",                                          // all_origin_takeover
		"all_origin_takeover_etcd_cert", "all_origin_takeover_etcd_key", // all_origin_takeover
		"all_origin_takeover_fence_dir", "all_origin_takeover_guest_launch", // all_origin_etcd_gate
	}
	alone := map[string]bool{} // those of the second half, which the whole check has to refuse
	for _, k := range want[slices.Index(want, "all_origin_emergency_boot_gate"):] {
		alone[k] = true
	}
	typ := reflect.TypeFor[Config]()
	for i := range typ.NumField() {
		key, _, _ := strings.Cut(typ.Field(i).Tag.Get("json"), ",")
		if !strings.HasPrefix(key, "all_origin") && key != "trim" && key != "metrics" {
			continue
		}
		c := good
		switch f := reflect.ValueOf(&c).Elem().Field(i); f.Kind() {
		case reflect.Bool:
			f.SetBool(true)
		case reflect.String:
			if f.String() == "" {
				f.SetString("/x")
			}
		case reflect.Int, reflect.Int64:
		case reflect.Slice:
			f.Set(reflect.ValueOf([]string{"https://127.0.0.1:1"}))
		default:
			t.Fatalf("%s is a %s", key, f.Kind())
		}
		if taken := checkTransactions(c) == nil; taken != slices.Contains(want, key) {
			t.Errorf("%s beside the key: taken %v", key, taken)
		}
		if alone[key] && checkW1Keys(c, true) == nil {
			t.Errorf("%s is taken without what it needs", key)
		}
	}
	// The flags of replication-serve.
	for name, o := range map[string]serveOptions{"--ordered-restart-port": {restartPort: 7001}, "--ordered-formation-dir": {formationDir: "/x/" + fsapi.UUID{1}.String()}, "--restart": {restart: true}} {
		c := good
		c.AllOriginReadiness = true
		if o.checkStart(c) == nil {
			t.Errorf("%s beside the key is taken", name)
		}
	}
	c := good
	c.AllOriginReadiness = true
	if err := (&serveOptions{versionGate: true}).checkStart(c); err != nil {
		t.Errorf("--version-gate beside the key: %v", err)
	}
}
