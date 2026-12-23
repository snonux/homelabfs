// Package csi_test checks the manifests of docs/spec/CSI-deployment.md. It needs
// no network and no cluster, and it applies nothing.
package csi_test

import (
	"bytes"
	"encoding/json"
	"io/fs"
	"maps"
	"net/netip"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"testing"

	"sigs.k8s.io/yaml"
)

const (
	driverNamespace = "homelabfs-csi"
	driverName      = "csi.homelabfs.buetow.org"
	spec            = "../../docs/spec/CSI-deployment.md"
)

type object struct {
	file string
	raw  map[string]any
}

// at walks into maps and lists; a missing step gives nil.
func at(v any, path ...any) any {
	for _, p := range path {
		switch p := p.(type) {
		case string:
			m, _ := v.(map[string]any)
			v = m[p]
		case int:
			l, _ := v.([]any)
			if p >= len(l) {
				return nil
			}
			v = l[p]
		}
	}
	return v
}

func str(v any, path ...any) string    { s, _ := at(v, path...).(string); return s }
func list(v any, path ...any) []any    { l, _ := at(v, path...).([]any); return l }
func (o object) kind() string          { return str(o.raw, "kind") }
func (o object) name() string          { return str(o.raw, "metadata", "name") }
func (o object) namespace() string     { return str(o.raw, "metadata", "namespace") }
func (o object) pod() any              { return at(o.raw, "spec", "template", "spec") }
func (o object) at(path ...any) any    { return at(o.raw, path...) }
func (o object) String() string        { return o.file + " " + o.kind() + " " + o.name() }
func strs(v any, path ...any) []string { return texts(list(v, path...)) }

func texts(l []any) (out []string) {
	for _, x := range l {
		s, _ := x.(string)
		out = append(out, s)
	}
	return out
}

var variable = regexp.MustCompile(`\$\{([A-Z0-9_]+)\}`)

func variables(t *testing.T) map[string]string {
	t.Helper()
	raw, err := os.ReadFile("example.env")
	if err != nil {
		t.Fatal(err)
	}
	out := map[string]string{}
	for line := range strings.Lines(string(raw)) {
		line = strings.TrimSpace(line)
		if line == "" || line[0] == '#' {
			continue
		}
		k, v, ok := strings.Cut(line, "=")
		if _, twice := out[k]; !ok || twice || v == "" {
			t.Fatalf("example.env: %q", line)
		}
		out[k] = v
	}
	return out
}

// render fills in the variables of every manifest and splits it into objects.
func render(t *testing.T) (all []object) {
	t.Helper()
	vars, used := variables(t), map[string]bool{}
	for _, dir := range []string{"driver", "canary"} {
		files, err := os.ReadDir(dir)
		if err != nil {
			t.Fatal(err)
		}
		for _, f := range files {
			file := filepath.Join(dir, f.Name())
			raw, err := os.ReadFile(file)
			if err != nil {
				t.Fatal(err)
			}
			text := variable.ReplaceAllStringFunc(string(raw), func(m string) string {
				name := m[2 : len(m)-1]
				if vars[name] == "" {
					t.Fatalf("%s: no value for %s", file, name)
				}
				used[name] = true
				return vars[name]
			})
			for _, doc := range strings.Split(text, "\n---\n") {
				o := object{file: file}
				if err := yaml.UnmarshalStrict([]byte(doc), &o.raw); err != nil {
					t.Fatalf("%s: %v", file, err)
				}
				all = append(all, o)
			}
		}
	}
	for name := range vars {
		if !used[name] {
			t.Errorf("example.env: %s is not used", name)
		}
	}
	return all
}

func only(t *testing.T, all []object, kind string) (out []object) {
	t.Helper()
	for _, o := range all {
		if o.kind() == kind {
			out = append(out, o)
		}
	}
	if len(out) == 0 {
		t.Fatalf("no %s", kind)
	}
	return out
}

func TestSchemas(t *testing.T) {
	s, seen := loadSchemas(t), map[string]bool{}
	for _, o := range render(t) {
		for _, bad := range s.object(o.raw) {
			t.Errorf("%s: %s", o, bad)
		}
		id := o.kind() + "/" + o.namespace() + "/" + o.name()
		if o.name() == "" || seen[id] {
			t.Errorf("%s: no name, or one that is used twice", o)
		}
		seen[id] = true
	}
}

// The complete list: a new object, and above all a right, a Secret or a
// StorageClass, needs a change here.
func TestObjects(t *testing.T) {
	var got []string
	for _, o := range render(t) {
		got = append(got, o.kind()+" "+o.namespace()+"/"+strings.ReplaceAll(o.name(), "05f4d88fe53d4fce9f56fad7ed48e680", "K"))
	}
	slices.Sort(got)
	run := "hfs-05f4d88fe53d4fce9f56fad7ed48e680"
	want := []string{
		"CSIDriver /" + driverName,
		"ConfigMap homelabfs-csi/homelabfs-csi",
		"DaemonSet homelabfs-csi/homelabfs-csi-node",
		"Deployment homelabfs-csi/homelabfs-csi-controller",
		"Namespace /hfs-K",
		"Namespace /homelabfs-csi",
		"PersistentVolume /hfs-K-music-writer",
		"PersistentVolume /hfs-K-sync-data",
		"PersistentVolumeClaim " + run + "/hfs-K-music-writer",
		"PersistentVolumeClaim " + run + "/hfs-K-sync-data",
		"ServiceAccount homelabfs-csi/homelabfs-csi-controller",
		"ServiceAccount homelabfs-csi/homelabfs-csi-node",
	}
	if !slices.Equal(got, want) {
		t.Errorf("objects:\n%s\nwant:\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
}

func TestCSIDriverObject(t *testing.T) {
	want := map[string]any{"attachRequired": false, "podInfoOnMount": true, "fsGroupPolicy": "None", "seLinuxMount": false,
		"requiresRepublish": false, "storageCapacity": false, "volumeLifecycleModes": []any{"Persistent"}}
	if got := only(t, render(t), "CSIDriver")[0].at("spec"); !reflect.DeepEqual(got, want) {
		t.Errorf("spec %v", got)
	}
}

func TestNamespaces(t *testing.T) {
	want := map[string]string{driverNamespace: "privileged", "hfs-05f4d88fe53d4fce9f56fad7ed48e680": "restricted"}
	for _, o := range only(t, render(t), "Namespace") {
		if got := str(o.raw, "metadata", "labels", "pod-security.kubernetes.io/enforce"); got != want[o.name()] {
			t.Errorf("%s: %q", o, got)
		}
	}
}

// What a pod may do, and that everything it names exists.
func TestPods(t *testing.T) {
	all := render(t)
	config := only(t, all, "ConfigMap")[0]
	var accounts []string
	for _, a := range only(t, all, "ServiceAccount") {
		if a.at("automountServiceAccountToken") != false {
			t.Errorf("%s mounts its token", a)
		}
		accounts = append(accounts, a.name())
	}
	images := regexp.MustCompile(`^[a-z0-9.-]+(/[a-z0-9._-]+)+@sha256:[0-9a-f]{64}$`)
	for _, o := range slices.Concat(only(t, all, "Deployment"), only(t, all, "DaemonSet")) {
		pod := o.pod()
		if o.namespace() != driverNamespace || str(pod, "serviceAccountName") != o.name() || !slices.Contains(accounts, o.name()) {
			t.Errorf("%s: namespace or service account", o)
		}
		if at(pod, "automountServiceAccountToken") != false || at(pod, "enableServiceLinks") != false {
			t.Errorf("%s: gets a token or the services' addresses", o)
		}
		if !reflect.DeepEqual(at(pod, "nodeSelector"), map[string]any{"homelabfs.buetow.org/canary": "true"}) || at(pod, "tolerations") != nil {
			t.Errorf("%s: runs on nodes that nobody labelled", o)
		}
		if l := o.at("spec", "selector", "matchLabels"); l == nil || !reflect.DeepEqual(l, o.at("spec", "template", "metadata", "labels")) {
			t.Errorf("%s: the selector does not match the pod", o)
		}
		for _, k := range []string{"hostNetwork", "hostPID", "hostIPC", "initContainers", "imagePullSecrets"} {
			if at(pod, k) != nil {
				t.Errorf("%s: %s", o, k)
			}
		}
		if str(pod, "securityContext", "seccompProfile", "type") != "RuntimeDefault" {
			t.Errorf("%s: seccomp", o)
		}
		root := o.kind() == "DaemonSet"
		if uid, _ := at(pod, "securityContext", "runAsUser").(float64); (uid == 0) != root || at(pod, "securityContext", "runAsNonRoot") == true == root {
			t.Errorf("%s: user %v", o, uid)
		}
		// Only the node pod leaves SELinux's confinement, and only an administrator
		// decides when a node gets a new version.
		var label, update any
		if root {
			label, update = map[string]any{"type": "spc_t"}, map[string]any{"type": "OnDelete"}
		}
		if got := at(pod, "securityContext", "seLinuxOptions"); !reflect.DeepEqual(got, label) {
			t.Errorf("%s: SELinux options %v, want %v", o, got, label)
		}
		if got := o.at("spec", "updateStrategy"); !reflect.DeepEqual(got, update) {
			t.Errorf("%s: update strategy %v, want %v", o, got, update)
		}
		volumes, mounted := map[string]bool{}, map[string]bool{}
		for _, v := range list(pod, "volumes") {
			volumes[str(v, "name")] = true
			for source := range v.(map[string]any) {
				if !slices.Contains([]string{"name", "configMap", "emptyDir", "hostPath"}, source) || source == "hostPath" && !root {
					t.Errorf("%s: volume %s from %s", o, str(v, "name"), source)
				}
			}
			if c := at(v, "configMap"); c != nil {
				if str(c, "name") != config.name() || len(list(c, "items")) == 0 {
					t.Errorf("%s: config map %v", o, c)
				}
				for _, i := range list(c, "items") {
					if str(config.raw, "data", str(i, "key")) == "" {
						t.Errorf("%s: no %s in the config map", o, str(i, "key"))
					}
				}
			}
		}
		for _, c := range list(pod, "containers") {
			name := o.String() + " " + str(c, "name")
			want := map[string]any{"allowPrivilegeEscalation": false, "readOnlyRootFilesystem": true, "capabilities": map[string]any{"drop": []any{"ALL"}}}
			if got := at(c, "securityContext"); !reflect.DeepEqual(got, want) {
				t.Errorf("%s: security context %v", name, got)
			}
			if !images.MatchString(str(c, "image")) {
				t.Errorf("%s: image %s", name, str(c, "image"))
			}
			if at(c, "ports") != nil || at(c, "envFrom") != nil || str(c, "resources", "limits", "memory") == "" {
				t.Errorf("%s: ports, envFrom or no memory limit", name)
			}
			for _, m := range list(c, "volumeMounts") {
				if !volumes[str(m, "name")] || at(m, "mountPropagation") != nil {
					t.Errorf("%s: mount %v", name, m)
				}
				mounted[str(m, "name")] = true
			}
		}
		if !maps.Equal(volumes, mounted) {
			t.Errorf("%s: volumes %v, mounted %v", o, volumes, mounted)
		}
	}
}

type contract struct {
	Command    string            `json:"command"`
	Controller []string          `json:"controller"`
	NodeLaunch []string          `json:"node-launch"`
	Registrar  []string          `json:"registrar"`
	Node       []string          `json:"node"`
	Unit       map[string]string `json:"unit"`
	HostPaths  map[string]string `json:"host_paths"`
	Images     map[string]string `json:"images"`
}

// The specification says once what the later task must build; the manifests use
// exactly that.
func TestSpecification(t *testing.T) {
	raw, err := os.ReadFile(spec)
	if err != nil {
		t.Fatal(err)
	}
	_, rest, ok := strings.Cut(string(raw), "```json contract\n")
	block, _, closed := strings.Cut(rest, "\n```")
	if !ok || !closed {
		t.Fatal("no contract block")
	}
	var c contract
	strict(t, block, &c)

	all := render(t)
	controller, daemon := only(t, all, "Deployment")[0].pod(), only(t, all, "DaemonSet")[0].pod()
	for _, x := range []struct {
		pod     any
		index   int
		name    string
		command []string
		args    []string
	}{
		{controller, 0, "controller", []string{c.Command}, c.Controller},
		{daemon, 0, "node-launch", []string{c.Command}, c.NodeLaunch},
		{daemon, 1, "registrar", nil, c.Registrar},
	} {
		got := at(x.pod, "containers", x.index)
		if str(got, "name") != x.name || !slices.Equal(strs(got, "command"), x.command) || !slices.Equal(strs(got, "args"), x.args) {
			t.Errorf("%s: %v %v", str(got, "name"), at(got, "command"), at(got, "args"))
		}
	}
	if len(list(controller, "containers")) != 1 || len(list(daemon, "containers")) != 2 {
		t.Error("another container")
	}
	var paths []string
	for _, v := range list(daemon, "volumes") {
		p := str(v, "hostPath", "path")
		if p == "" {
			continue
		}
		paths = append(paths, p)
		var users []string
		for _, c := range list(daemon, "containers") {
			if slices.ContainsFunc(list(c, "volumeMounts"), func(m any) bool { return str(m, "name") == str(v, "name") }) {
				users = append(users, str(c, "name"))
			}
		}
		// The contract names the one container that may have the path.
		if user, _, _ := strings.Cut(c.HostPaths[p], ":"); !slices.Equal(users, []string{user}) {
			t.Errorf("host path %s is mounted by %v, want %q alone", p, users, user)
		}
	}
	slices.Sort(paths)
	if want := slices.Sorted(maps.Keys(c.HostPaths)); !slices.Equal(paths, want) {
		t.Errorf("host paths %v, want %v", paths, want)
	}

	// The image variables, before they are filled in.
	images := map[string]bool{}
	for _, file := range []string{"driver/controller.yaml", "driver/node.yaml"} {
		raw, err := os.ReadFile(file)
		if err != nil {
			t.Fatal(err)
		}
		for _, m := range regexp.MustCompile(`(?m)^\s*image: (.*)$`).FindAllStringSubmatch(string(raw), -1) {
			images[strings.TrimSuffix(strings.TrimPrefix(m[1], "${"), "}")] = true
		}
	}
	if want := slices.Sorted(maps.Keys(c.Images)); !slices.Equal(slices.Sorted(maps.Keys(images)), want) {
		t.Errorf("images %v, want %v", images, want)
	}

	// The socket: what the driver opens is what kubelet is told, and the registrar
	// sees it through its mount.
	socket := "/var/lib/kubelet/plugins/" + driverName + "/csi.sock"
	if !slices.Contains(c.Node, "--endpoint=unix://"+socket) || !slices.Contains(c.Registrar, "--kubelet-registration-path="+socket) {
		t.Error("the driver's socket differs from the registered one")
	}
	// The rule from task ua5.
	if c.Unit["KillMode"] != "process" || c.Unit["SendSIGKILL"] != "no" || c.Unit["Restart"] != "no" {
		t.Errorf("unit %v", c.Unit)
	}
	grace, _ := at(daemon, "terminationGracePeriodSeconds").(float64)
	if stop := json.Number(c.Unit["TimeoutStopSec"]); func() float64 { f, _ := stop.Float64(); return f }() >= grace || stop == "" {
		t.Errorf("the pod's grace period %v must be longer than the unit's %s", grace, stop)
	}
	// The key's directory is named, and no pod mounts it.
	if !slices.Contains(c.Node, "--credentials=/etc/homelabfs-csi") {
		t.Error("credentials")
	}
}

func strict(t *testing.T, raw string, v any) {
	t.Helper()
	d := json.NewDecoder(bytes.NewReader([]byte(raw)))
	d.DisallowUnknownFields()
	if err := d.Decode(v); err != nil {
		t.Fatalf("%v in %s", err, raw)
	}
}

func TestClaimsAndVolumes(t *testing.T) {
	all := render(t)
	claims := map[string]object{}
	for _, c := range only(t, all, "PersistentVolumeClaim") {
		claims[c.namespace()+"/"+c.name()] = c
	}
	volumes := only(t, all, "PersistentVolume")
	if len(volumes) != len(claims) {
		t.Errorf("%d volumes, %d claims", len(volumes), len(claims))
	}
	for _, v := range volumes {
		c, ok := claims[str(v.raw, "spec", "claimRef", "namespace")+"/"+str(v.raw, "spec", "claimRef", "name")]
		if !ok || str(c.raw, "spec", "volumeName") != v.name() {
			t.Fatalf("%s is not bound to its claim both ways", v)
		}
		for _, o := range []object{v, c} {
			// Set and empty: absent would mean the cluster's default class.
			if class, ok := o.at("spec", "storageClassName").(string); !ok || class != "" {
				t.Errorf("%s: storage class", o)
			}
			if !slices.Equal(strs(o.raw, "spec", "accessModes"), []string{"ReadWriteOnce"}) || str(o.raw, "spec", "volumeMode") != "Filesystem" {
				t.Errorf("%s: modes", o)
			}
		}
		if str(v.raw, "spec", "persistentVolumeReclaimPolicy") != "Retain" || at(v.raw, "spec", "mountOptions") != nil {
			t.Errorf("%s: reclaim policy or mount options", v)
		}
		if got := v.at("spec", "csi").(map[string]any); str(got, "driver") != driverName || len(got) != 2 {
			t.Errorf("%s: %v", v, got)
		}
		_, view, _ := strings.Cut(str(v.raw, "spec", "csi", "volumeHandle"), "/")
		if v.name() != c.namespace()+"-"+view || c.name() != v.name() {
			t.Errorf("%s: name", v)
		}
	}
}

// Nothing of the real cluster, in the rendered text and in comments.
func TestNoProductionNames(t *testing.T) {
	names := regexp.MustCompile(`(?i)\b(f[0-3]|r[0-2]|f3s|rocky[0-9]*|wg[0-9]|paul|snonux|iormesh|infra|carp|stunnel|navidrome|immich|syncthing|shuriken|audiobookshelf|miniflux|kobo\w*|pkgrepo|kube-system|default)\b|k3svolumes|/data/|\.lan\b|foo\.zone|irregular`)
	domains := regexp.MustCompile(`[a-z0-9.-]*buetow\.org`)
	addresses := regexp.MustCompile(`\b\d{1,3}(\.\d{1,3}){3}\b|\b[0-9a-f]{0,4}(:[0-9a-f]{0,4}){3,}\b`)
	uuids := regexp.MustCompile(`\b[0-9a-f]{8}(-[0-9a-f]{4}){3}-[0-9a-f]{12}\b`)
	mapping, err := os.ReadFile("../../docs/Canary-volumes.md")
	if err != nil {
		t.Fatal(err)
	}
	allowed := string(mapping) + " 00000000-0000-4000-8000-000000000001"
	reserved := netip.MustParsePrefix("192.0.2.0/24")
	err = filepath.WalkDir(".", func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() || !strings.HasSuffix(path, ".yaml") && !strings.HasSuffix(path, ".env") {
			return err
		}
		raw, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		text := string(raw)
		for _, m := range names.FindAllString(strings.ReplaceAll(text, "never a default class", ""), -1) {
			t.Errorf("%s: %q", path, m)
		}
		for _, m := range domains.FindAllString(text, -1) {
			if m != driverName && m != "homelabfs.buetow.org" {
				t.Errorf("%s: domain %s", path, m)
			}
		}
		for _, m := range addresses.FindAllString(text, -1) {
			if a, err := netip.ParseAddr(m); err != nil || !reserved.Contains(a) {
				t.Errorf("%s: address %s", path, m)
			}
		}
		for _, m := range uuids.FindAllString(text, -1) {
			if !strings.Contains(allowed, m) {
				t.Errorf("%s: %s is no documentary identity", path, m)
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}
