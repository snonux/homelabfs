package smokeadapter

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// For the measurements on FreeBSD by hand: with HFS_WRITE_SCRIPTS=DIR it writes the exact
// line of every host script there as NAME.sh, which takes the script's arguments:
//
//	sh DIR/stop.sh CONFIG PID_FILE PID
//	sh DIR/kept.sh HOST_DIR PID_FILE MARK_SHA256 CONFIG_SHA256
//	sh DIR/log.sh LOG 245760
//	sh DIR/remove.sh RUN VOLUME MARK_SHA256 CONFIG_SHA256 CONTROL_NAME VOLUME_UUID LOG_SHA256
//
// remove-a.sh, remove-b.sh and remove-c.sh are for the nodes of a volume on three, with the same
// arguments; the configuration and the log are those of that node.
func TestWriteHostScripts(t *testing.T) {
	dir := os.Getenv("HFS_WRITE_SCRIPTS")
	if dir == "" {
		dir = t.TempDir()
	}
	bodies := map[string]string{"host-dir": hostDirBody, "node-init": nodeInitBody, "config": configBody, "volume-init": volumeInitBody,
		"serve": serveBody, "stop": stopBody, "log": logBody, "remove": removeBody, "residue": residueBody, "journal": journalBody, "kept": keptBody}
	for _, role := range []string{"a", "b", "c"} {
		bodies["remove-"+role] = ofThreeNodes(role).removeBody("remove-" + role)
	}
	for name, body := range bodies {
		c, err := script{name: name, body: body}.command()
		if err != nil || !strings.HasSuffix(c.line, "hfs-smoke") {
			t.Fatalf("%s: %v", name, err)
		}
		limit := "timeout -k 5 40 "
		if name == "serve" {
			limit = "timeout --foreground -k 5 40 "
		}
		must(t, os.WriteFile(filepath.Join(dir, name+".sh"), []byte(limit+c.line+` "$@"`+"\n"), 0o600))
	}
}
