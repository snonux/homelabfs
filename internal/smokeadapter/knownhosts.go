package smokeadapter

import (
	"encoding/base64"
	"fmt"
	"strings"
)

// checkKnownHosts accepts a known_hosts file in which each alias has exactly one
// plain line and no two aliases have the same key. Certificates, revocations,
// hashed names and patterns are refused anywhere in it: with them, what one line
// admits cannot be read from the line. So is every byte but printable ASCII, space,
// tab and the line end: ssh ends a field only at a space or a tab, and other white
// space would let one line look like another to a reader.
func checkKnownHosts(raw []byte, aliases ...string) error {
	keys := map[string]string{} // alias to key
	for n, line := range strings.Split(string(raw), "\n") {
		line = strings.TrimSuffix(line, "\r")
		if strings.ContainsFunc(line, func(r rune) bool { return r != '\t' && (r < ' ' || r > '~') }) {
			return fmt.Errorf("known_hosts line %d has a character that is not plain ASCII text", n+1)
		}
		if strings.TrimSpace(line) == "" || strings.HasPrefix(line, "#") {
			continue
		}
		fields := strings.FieldsFunc(line, func(r rune) bool { return r == ' ' || r == '\t' })
		if len(fields) < 3 || strings.ContainsAny(fields[0], "@|*?![") || line[0] == ' ' || line[0] == '\t' {
			return fmt.Errorf("known_hosts line %d is not plain names, key type and key", n+1)
		}
		blob, err := base64.StdEncoding.DecodeString(fields[2])
		if err != nil || !strings.HasPrefix(string(blob), "\x00\x00\x00"+string(rune(len(fields[1])))+fields[1]) {
			return fmt.Errorf("known_hosts line %d has no %s key", n+1, fields[1])
		}
		for _, name := range strings.Split(fields[0], ",") {
			for _, alias := range aliases {
				if !strings.EqualFold(name, alias) {
					continue
				}
				if keys[alias] != "" {
					return fmt.Errorf("known_hosts names %s twice", alias)
				}
				keys[alias] = string(blob)
			}
		}
	}
	seen := map[string]string{}
	for _, alias := range aliases {
		key := keys[alias]
		if key == "" {
			return fmt.Errorf("known_hosts has no key for %s", alias)
		}
		if other, taken := seen[key]; taken {
			return fmt.Errorf("%s and %s have the same host key", other, alias)
		}
		seen[key] = alias
	}
	return nil
}
