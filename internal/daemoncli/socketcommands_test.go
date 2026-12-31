package daemoncli

import (
	"bytes"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/recovery/tornwitness"
	"git.buetow.org/homelabfs/internal/sockpath"
)

// What a command does with a control_dir that is too long for the admin socket.
const (
	sockAsks    = "asks"  // binds or dials a socket: refuses before anything is made
	sockReads   = "reads" // uses no socket: reads the configuration as before
	sockWarns   = "warns" // makes what no daemon can serve there: goes on with one line
	sockOwnRoot = "own"   // behavior: no configuration, its own check of --control-root
)

// socketCommands says for every command of the daemon whether it asks, with
// the arguments that bring it to its configuration. FILE is the configuration,
// DIR a new directory that is too long, STREAM and MARK a journal and a position in it. A new command needs an entry here:
// sockAsks, if it binds or dials a socket in control_dir, with withSockets.
var socketCommands = map[string]struct{ does, args string }{
	"-version":            {sockReads, ""}, // these three print the version and read nothing
	"--version":           {sockReads, ""},
	"version":             {sockReads, ""},
	"behavior":            {sockOwnRoot, ""},
	"node-init":           {sockWarns, "--control DIR"},
	"volume-init":         {sockWarns, "--config FILE --disposable-validation"},
	"inspect":             {sockReads, "--config FILE"},
	"volume-repair-tail":  {sockReads, "--config FILE --disposable-validation"},
	"journal-repair-tail": {sockReads, "--config FILE --disposable-validation"},
	"journal-witness":     {sockReads, "--config FILE --disposable-validation --stream STREAM --sequence 1 --end MARK --origin-starts MARK"},
	"disk-fill":           {sockReads, "--config FILE --a DIR --b DIR"},
	"authority-install":   {sockReads, "--config FILE --authority FILE --cluster 33333333-3333-4333-8333-333333333333"},
	// It asks etcd and no daemon.
	"authority-register": {sockReads, "--config FILE --authority FILE --cluster 33333333-3333-4333-8333-333333333333 --etcd-cert FILE --etcd-key FILE"},
	// Offline: they take the locks of a stopped daemon.
	"rollback-state":  {sockReads, "--config FILE --out DIR"},
	"rollback-shut":   {sockReads, "--config FILE --order FILE --out DIR"},
	"rollback-retire": {sockReads, "--config FILE --order FILE --out DIR"},
	// Offline as authority-install. Off by default; the test switches it on.
	"authority-replace":   {sockReads, "--config FILE --authority FILE --cluster 33333333-3333-4333-8333-333333333333 --replaces " + strings.Repeat("0", 64)},
	"nfs-csi-init":        {sockReads, "--config FILE --disposable-validation"},
	"status":              {sockAsks, "--config FILE"},
	"nfs-status":          {sockAsks, "--config FILE"},
	"mount":               {sockAsks, "--config FILE --disposable-validation --self-client"},
	"serve":               {sockAsks, "--config FILE --disposable-validation --self-client"},
	"nfs-serve":           {sockAsks, "--config FILE --disposable-validation"},
	"nfs-supervise":       {sockAsks, "--config FILE --disposable-validation"},
	"replication-serve":   {sockAsks, "--config FILE"},
	"emergency":           {sockAsks, "--config FILE --status"},
	"recovery":            {sockOwnRoot, ""}, // no configuration; admin.CallRecovery checks --socket
	"snapshot":            {sockAsks, "status --config FILE --set 44444444-4444-4444-8444-444444444444"},
	"replica-inspect":     {sockAsks, "--config FILE --volume 55555555-5555-4555-8555-555555555555 --slot 1"},
	"replica-resync":      {sockAsks, "--config FILE --volume 55555555-5555-4555-8555-555555555555 --replica 66666666-6666-4666-8666-666666666666"},
	"transaction":         {sockAsks, "--config FILE --volume 55555555-5555-4555-8555-555555555555 --number 1 status"},
	"metrics":             {sockAsks, "--config FILE --textfile DIR"},
	"health":              {sockAsks, "--config FILE"},
	"takeover-plan":       {sockAsks, "--config FILE"},
	"takeover-start":      {sockAsks, "--config FILE --volume 55555555-5555-4555-8555-555555555555 --lost-node 66666666-6666-4666-8666-666666666666 --authority " + strings.Repeat("0", 64)},
	"takeover-floors":     {sockAsks, "--config FILE --volume 55555555-5555-4555-8555-555555555555"},
	"takeover-base":       {sockAsks, "--config FILE --volume 55555555-5555-4555-8555-555555555555"},
	"takeover-journals":   {sockReads, "--config FILE --authority " + strings.Repeat("0", 64)},
	"etcd-accept":         {sockAsks, "--config FILE --volume 55555555-5555-4555-8555-555555555555 --etcd 00000000000000ff --revision 7"},
	"fence-statement":     {sockAsks, "--config FILE --by tester --nothing-else"},
	"guest-launch":        {sockReads, "--out relative"}, // no configuration, no socket
	"takeover-end":        {sockAsks, "--config FILE --volume 55555555-5555-4555-8555-555555555555 --attempt 77777777-7777-4777-8777-777777777777"},
	"nfs-csi-claim":       {sockAsks, "--config FILE"},
	"nfs-csi-end-refused": {sockAsks, "--config FILE --stage 1"},
	// They read files that somebody carried, and the last two ask etcd.
	"rollback-check":   {sockReads, "--content --set-dir DIR --signer " + strings.Repeat("0", 64) + " --view-out DIR/view --report-out DIR/report"},
	"rollback-approve": {sockReads, "--plan DIR"},
	"rollback-plan":    {sockReads, "--config FILE --etcd-cert DIR --etcd-key DIR --view DIR --checked DIR --statement DIR --a DIR --b DIR --c DIR --out DIR"},
	"rollback-run":     {sockReads, "--config FILE --etcd-cert DIR --etcd-key DIR --plan DIR --view DIR --dir DIR"},
	// It asks the daemon that waits.
	"rollback-install": {sockAsks, "--config FILE --record --order DIR --out DIR"},
	// They ask the running daemons for their launches.
	"authority-first":          {sockAsks, "--disposable-validation --a FILE --b FILE --c FILE --output DIR"},
	"authority-first-identity": {sockAsks, "--disposable-validation --config FILE --output DIR"},
}

// daemonCommands are the commands that cli.go dispatches: the names that Run
// compares its first argument with, and the list of parseVolumeFlags.
func daemonCommands(t *testing.T) []string {
	t.Helper()
	raw, err := os.ReadFile("cli.go")
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, m := range regexp.MustCompile(`args\[0\] == "([a-z-]+)"`).FindAllStringSubmatch(string(raw), -1) {
		names = append(names, m[1])
	}
	list := regexp.MustCompile(`(?m)^\tcase ("volume-init",.*):$`).FindStringSubmatch(string(raw))
	if list == nil || len(names) < 12 {
		t.Fatalf("cli.go has another form: %d commands and the list %q", len(names), list)
	}
	for _, m := range regexp.MustCompile(`"([a-z-]+)"`).FindAllStringSubmatch(list[1], -1) {
		names = append(names, m[1])
	}
	return names
}

const socketRefusal = "control_dir: the unix socket path"

// runTooLong runs one command on a configuration whose admin socket is one byte
// too long, and returns the configuration, what it wrote to stderr and its error.
func runTooLong(t *testing.T, command, args string) (Config, string, error) {
	t.Helper()
	c, file := longControl(t, "admin-"+strings.Repeat("1", 36)+".sock", sockpath.Max+1)
	writeAllOrigin(t, file, c)
	fresh := filepath.Join(filepath.Dir(file), strings.Repeat("n", len(filepath.Base(c.ControlDir))))
	var out, logs bytes.Buffer
	err := Run(t.Context(), commandLine(t, command, args, file, fresh), &out, &logs)
	if strings.Contains(args, "FILE") { // the arguments reach the configuration: without one, that is the error
		absent := Run(t.Context(), commandLine(t, command, args, file+".absent", fresh), &out, &bytes.Buffer{})
		if absent == nil || !strings.Contains(absent.Error(), "configuration: ") {
			t.Fatalf("%s %s does not come to its configuration: %v", command, args, absent)
		}
	}
	return c, logs.String(), err
}

// commandLine fills the places of an entry's arguments.
func commandLine(t *testing.T, command, args, file, dir string) []string {
	t.Helper()
	id, err := fsapi.ParseUUID("55555555-5555-4555-8555-555555555555")
	if err != nil {
		t.Fatal(err)
	}
	stream := tornwitness.StreamText(record.OriginStream{Cluster: record.UUID(id), Volume: record.UUID(id), Generation: record.UUID(id), Configuration: record.UUID(id), Epoch: 1, Origin: record.UUID(id), Journal: record.UUID(id)})
	fill := strings.NewReplacer("FILE", file, "DIR", dir, "STREAM", stream, "MARK", "1-"+strings.Repeat("0", 64))
	argv := []string{command}
	for _, a := range strings.Fields(args) {
		argv = append(argv, fill.Replace(a))
	}
	return argv
}

// Every command of the daemon has an entry, and does what it says: a command
// that binds or dials refuses the directory and makes nothing, one that reads
// goes as far as before, and volume-init and node-init go on with one line
// that names the limit.
func TestEveryCommandKnowsWhetherItAsksForTheSocketPath(t *testing.T) {
	authorityReplaceOn = true // else that command ends before it reads anything
	t.Cleanup(func() { authorityReplaceOn = false })
	names := daemonCommands(t)
	if len(names) != len(socketCommands) {
		t.Errorf("cli.go dispatches %d commands, socketCommands lists %d", len(names), len(socketCommands))
	}
	for _, name := range names {
		entry, ok := socketCommands[name]
		if !ok {
			t.Errorf("%s: a command without an entry in socketCommands", name)
			continue
		}
		t.Run(name, func(t *testing.T) {
			if entry.does == sockOwnRoot {
				if err := validateBehaviorSocketPath("/" + strings.Repeat("r", sockpath.Max)); err == nil {
					t.Fatal("behavior takes a control root that is too long")
				}
				return
			}
			c, logs, err := runTooLong(t, name, entry.args)
			refused := err != nil && strings.Contains(err.Error(), socketRefusal)
			warned := strings.Count(logs, "warning: no daemon can serve this volume here: "+socketRefusal)
			switch {
			case refused != (entry.does == sockAsks):
				t.Fatalf("refused for the socket path: %v (%v), the entry says %s", refused, err, entry.does)
			case entry.does == sockWarns && (err != nil || warned != 1 || !strings.Contains(logs, "limit on this system is")):
				t.Fatalf("%v, %d warning lines in %q, want it to go on with one", err, warned, logs)
			case entry.does != sockWarns && warned != 0:
				t.Fatalf("a warning from a command that %s: %q", entry.does, logs)
			}
			if entries, readErr := os.ReadDir(c.ControlDir); entry.does == sockAsks && (readErr != nil || len(entries) != 1) {
				t.Fatalf("the refusal changed the control directory: %v, %v", entries, readErr)
			}
			if _, statErr := os.Lstat(c.VolumeDir); entry.does == sockAsks && !os.IsNotExist(statErr) {
				t.Fatalf("the refusal made the volume directory: %v", statErr)
			}
		})
	}
}

// What works today in a directory that is too long still works: a volume is
// made there with the warning, inspected, and nfs-serve --refuse-all, which
// makes no admin socket, is not refused for it.
func TestTooLongControlDirStillInitializesAndInspects(t *testing.T) {
	c, file := longControl(t, "admin-"+strings.Repeat("1", 36)+".sock", sockpath.Max+40)
	writeAllOrigin(t, file, c)
	var out, logs bytes.Buffer
	if err := Run(t.Context(), []string{"volume-init", "--config", file, "--disposable-validation"}, &out, &logs); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(logs.String(), socketRefusal) {
		t.Fatalf("volume-init without the warning: %q", logs.String())
	}
	out.Reset()
	logs.Reset()
	if err := Run(t.Context(), []string{"inspect", "--config", file}, &out, &logs); err != nil || !strings.Contains(out.String(), c.VolumeID) || logs.Len() != 0 {
		t.Fatalf("inspect: %v, %q, %q", err, out.String(), logs.String())
	}
	err := Run(t.Context(), []string{"nfs-serve", "--config", file, "--disposable-validation", "--refuse-all"}, &out, &logs)
	if err != errNFSKeysAbsent {
		t.Fatalf("nfs-serve --refuse-all: %v, want only the missing NFS keys", err)
	}
}

// A directory that fits gets no warning line.
func TestNoWarningWhereTheSocketFits(t *testing.T) {
	if got := nodeSocketWarning("/short") + socketWarning(Config{ControlDir: "/short", VolumeID: strings.Repeat("1", 36)}); got != "" {
		t.Fatalf("warning %q", got)
	}
	long := "/" + strings.Repeat("d", sockpath.Max)
	if got := nodeSocketWarning(long); strings.Count(got, "\n") != 1 || !strings.HasSuffix(got, "\n") || !strings.Contains(got, "control_dir") {
		t.Fatalf("node-init's warning: %q", got)
	}
}
