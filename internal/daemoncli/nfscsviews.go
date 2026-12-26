package daemoncli

// Several whole-volume views in one daemon (task zb5), off by default: only the
// optional views list in the nfs_csi file turns them on. Without it the daemon
// serves one view, as before. Each extra view has its own port on nfs_listen's
// address, its own front end and its own enforcement. The volume still has one
// exclusive stage (D7): staging another view is refused. No sharing, no subtree.

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/netip"
)

const maxCSIViews = 8 // including the primary view

// csiView is one extra whole-volume view. The primary view stays view, read_only
// and nfs_listen.
type csiView struct {
	View     string `json:"view"`
	ReadOnly bool   `json:"read_only,omitempty"`
	Port     int    `json:"port"`
}

func (f csiFile) views() []csiView {
	out := []csiView{{View: f.View, ReadOnly: f.ReadOnly}}
	return append(out, f.Views...)
}

func (f csiFile) kindOf(view string) (readOnly bool, ok bool) {
	for _, v := range f.views() {
		if v.View == view {
			return v.ReadOnly, true
		}
	}
	return false, false
}

func csiViewName(s string) bool {
	if len(s) == 0 || len(s) > 63 || s[0] == '-' || s[len(s)-1] == '-' {
		return false
	}
	for _, c := range []byte(s) {
		if (c < 'a' || c > 'z') && (c < '0' || c > '9') && c != '-' {
			return false
		}
	}
	return true
}

// checkCSIViewsJSON refuses a views list whose object keys are not exactly view,
// read_only and port. encoding/json would otherwise match View as view.
func checkCSIViewsJSON(raw json.RawMessage) error {
	d := json.NewDecoder(bytes.NewReader(raw))
	t, err := d.Token()
	if err != nil || t != json.Delim('[') {
		return fmt.Errorf("nfs_csi: views must be a list")
	}
	for i := 0; d.More(); i++ {
		if err := checkCSIViewJSON(d, i); err != nil {
			return err
		}
	}
	if t, err = d.Token(); err != nil || t != json.Delim(']') {
		return fmt.Errorf("nfs_csi: views must be a list")
	}
	return nil
}

func checkCSIViewJSON(d *json.Decoder, i int) error {
	t, err := d.Token()
	if err != nil || t != json.Delim('{') {
		return fmt.Errorf("nfs_csi: views[%d] must be an object", i)
	}
	seen := map[string]bool{}
	for d.More() {
		t, err := d.Token()
		key, ok := t.(string)
		if err != nil || !ok || seen[key] {
			return fmt.Errorf("nfs_csi: views[%d]: duplicate or invalid JSON key %v", i, t)
		}
		switch key {
		case "view", "read_only", "port":
		default:
			return fmt.Errorf("nfs_csi: views[%d]: unknown JSON key %q; field names are case-sensitive", i, key)
		}
		seen[key] = true
		var v json.RawMessage
		if err := d.Decode(&v); err != nil {
			return err
		}
	}
	if t, err = d.Token(); err != nil || t != json.Delim('}') {
		return fmt.Errorf("nfs_csi: views[%d] must be an object", i)
	}
	return nil
}

func checkCSIViews(c Config, f csiFile) error {
	if len(f.Views) == 0 {
		return nil
	}
	if 1+len(f.Views) > maxCSIViews {
		return fmt.Errorf("nfs_csi: at most %d views", maxCSIViews)
	}
	listen, err := netip.ParseAddrPort(c.NFSListen)
	if err != nil {
		return fmt.Errorf("nfs_csi: views need nfs_listen: %w", err)
	}
	seenName := map[string]bool{f.View: true}
	seenPort := map[int]bool{int(listen.Port()): true, f.APIPort: true, nfsReservedPort: true}
	for i, v := range f.Views {
		if err := checkCSIView(v, i, seenName, seenPort); err != nil {
			return err
		}
	}
	return nil
}

func checkCSIView(v csiView, i int, seenName map[string]bool, seenPort map[int]bool) error {
	switch {
	case !csiViewName(v.View):
		return fmt.Errorf("nfs_csi: views[%d]: view %q", i, v.View)
	case seenName[v.View]:
		return fmt.Errorf("nfs_csi: views[%d]: view %q is listed twice", i, v.View)
	case v.Port < 1024 || v.Port > 65535:
		return fmt.Errorf("nfs_csi: views[%d]: port %d", i, v.Port)
	case seenPort[v.Port]:
		return fmt.Errorf("nfs_csi: views[%d]: port %d is taken", i, v.Port)
	}
	seenName[v.View] = true
	seenPort[v.Port] = true
	return nil
}

func (f csiFile) extraListen(c Config) ([]netip.AddrPort, error) {
	listen, err := netip.ParseAddrPort(c.NFSListen)
	if err != nil {
		return nil, err
	}
	var out []netip.AddrPort
	for _, v := range f.Views {
		out = append(out, netip.AddrPortFrom(listen.Addr(), uint16(v.Port)))
	}
	return out, nil
}
