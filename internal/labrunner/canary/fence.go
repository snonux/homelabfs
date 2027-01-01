package canary

import (
	"net/netip"
	"strings"
)

// writes has the writer at C begin, in a directory of its own.
func (b *builder) writes() {
	at, dir := b.Client.Name, b.Client.Dir
	b.file("program-writer", at, "the program that writes on and on", dir+"/writer.py", writerProgram)
	b.file("program-writer-check", at, "the program that compares it afterwards", dir+"/writer-check.py", writerCheck)
	said := dir + "/writer" + b.nth() + ".said"
	b.add(Step{Name: "no-writer", At: at, Does: "no program of an earlier attempt is at work", Until: true, Check: "up", Script: "touch " + dir + "/stop; " + b.noProgram() + "echo up"})
	b.add(Step{Name: "writer", At: at, Does: "a client writes at C from now on", Seen: seen(said + ".pid"),
		Script: "rm -f " + dir + "/stop; " + detached("writer.py "+dir+"/c/written"+b.nth()+" "+dir+"/stop", said, dir)})
	b.add(Step{Name: "writer-goes", At: at, Does: "wait for five rounds", Until: true, Check: "up", Script: lives(said) + atLeast("^ROUND ", 5, said)})
}

func (b *builder) nth() string { return "-" + string(rune('0'+b.attempt)) }

// noProgram fails as long as one of the detached programs runs on the client.
func (b *builder) noProgram() string {
	return "for f in " + b.Client.Dir + "/*.pid; do [ ! -e $f ] || ! grep -qs '[.]py' /proc/$(cat $f)/cmdline || { echo \"$f still runs\" >&2; exit 1; }; done; "
}

func seen(file string) string { return "if [ -e " + file + " ]; then echo yes; else echo no; fi" }

// detached starts a program that outlives this login. What it says goes to a file, and its number to a file beside that.
func detached(program, said, dir string) string {
	return "cd " + dir + "; : >" + said + "; { setsid nohup python3 " + program + " >>" + said + " 2>&1 </dev/null & echo $! >" + said + ".pid; }"
}

// lives says "died", which ends the exercise as failed, if the program met an error that it does not expect.
func lives(said string) string {
	return "! grep -q '^Traceback' " + said + " || { tail -n 5 " + said + "; echo died; exit 0; }; "
}

func atLeast(line string, n int, said string) string {
	return `[ "$(grep -c "` + line + `" ` + said + `)" -ge ` + string(rune('0'+n)) + ` ] && echo up`
}

// ends stops the writer in order, and compares what it left.
func (b *builder) endsWriter() {
	at, dir := b.Client.Name, b.Client.Dir
	said := dir + "/writer" + b.nth() + ".said"
	b.add(Step{Name: "writer-ends", At: at, Does: "the writer ends by itself", Until: true, Check: "up", Script: lives(said) + "touch " + dir + "/stop; grep -q '^ALL ' " + said + " && echo up"})
	b.add(Step{Name: "writer-whole", At: at, Does: "each of its rounds was done once, and is there", Judge: true, Script: b.python("writer-check.py") + " " + dir + "/c/written" + b.nth() + " " + said})
}

// loads leaves a client at work at C, for a power-off.
func (b *builder) loads() {
	b.shows = "a client writes at C, and goes on behind this exercise"
	b.not = []string{"what becomes of its writes: the manifest of the power-off compares them"}
	b.mounts("c")
	b.writes()
}

// cutRule marks the rules of this tool in the filter of A's guest.
const cutRule = "hfs-canary-cut"

// fences is rows F01 and K of the guest caches: the owner lives and is cut off, with a client below it.
func (b *builder) fences() {
	a, c, at, dir := b.a(), b.c(), b.Client.Name, b.Client.Dir
	b.shows = "the owner was cut off in a guest that ran on; its client, with files open, locked and mapped, had no write confirmed once the pair had stopped and read nothing once the volume had moved; " +
		"the new owner has every write that any client was told of; a client at C went on without an error; and the old owner came back and keeps copies"
	b.not = []string{"the loss of a physical host: no script here cuts the power of one", "what A answers once the cut is gone: its guest is stopped below it", "that an old client forgets pages of its own cache: it may read them until it lets go of the mount, and it cannot write them",
		"a takeover without a person: each stop of a guest is approved by one"}
	b.mounts("ac")
	b.writes()
	said := dir + "/holder" + b.nth() + ".said"
	held := "/held" + b.nth()
	b.file("program-holder", at, "the client of the owner that will be cut off", dir+"/holder.py", holderProgram)
	b.file("program-holder-check", at, "the program that compares it afterwards", dir+"/holder-check.py", holderCheck)
	b.add(Step{Name: "holder", At: at, Does: "a client opens, locks and maps files at A, and writes to them from now on", Seen: seen(said + ".pid"), Script: detached("holder.py "+dir+"/a"+held, said, dir)})
	for _, what := range []string{"WRITE", "STORE", "READ"} {
		b.add(Step{Name: "holder-goes-" + strings.ToLower(what), At: at, Does: "wait until A confirmed some", Until: true, Check: "up", Script: lives(said) + atLeast("^"+what+" ", 5, said)})
	}
	b.unblocked("plan-before")
	b.add(Step{Name: "attempt-before", At: c.Name, Does: "which attempt C knows from before, and the daemon of A as C knows it", Until: true, Check: "attempt-before", Script: b.status(c)})
	b.add(Step{Name: "launch-before", At: a.Name, Does: "which launch of A's guest this is: the only one that may be stopped", Check: "launch", Script: "cat " + a.Launch})
	b.add(Step{Name: "mark-cut", At: at, Does: "the time, by the clock of both clients", Script: "[ -s " + dir + "/cut" + b.nth() + " ] || date +%s.%N >" + dir + "/cut" + b.nth()})
	b.add(Step{Name: "holder-lives", At: at, Does: "A still confirms to its client, right before the cut", Until: true, Check: "up",
		Script: lives(said) + "for w in WRITE STORE READ; do awk -v w=$w -v t=$(cat " + dir + "/cut" + b.nth() + ") '$1 == w && $NF > t {n = 1} END {exit !n}' " + said + "; done; echo up"})
	b.add(Step{Name: "cut", At: a.Name, Does: "cut A off from B, C and etcd by a filter in its own guest. Its client still reaches it", Seen: "if ipfw list 2>/dev/null | grep -q " + cutRule + "-done; then echo yes; else echo no; fi", Script: b.cut()})
	b.add(Step{Name: "takeover", At: c.Name, Does: "C begins the takeover", Limit: b.Limits.Settle, Seen: b.status(c), SeenCheck: "attempt-new", Check: "begun",
		Script: b.Program + " takeover-start" + b.named(c)})
	b.add(Step{Name: "pair-stopped", At: c.Name, Does: "wait until B and C confirm nothing any more, and C asks for a person", Until: true, Limit: b.Limits.Recover, Check: "asks", Script: b.status(c)})
	b.add(Step{Name: "mark-stopped", At: at, Does: "the time, by the clock of both clients", Script: "[ -s " + dir + "/stopped" + b.nth() + " ] || date +%s.%N >" + dir + "/stopped" + b.nth()})
	b.add(Step{Name: "quiet", At: at, Does: "for 20 seconds no client has a write confirmed", Judge: true,
		Script: "cd " + dir + "; n() { cat writer" + b.nth() + ".said holder" + b.nth() + ".said | grep -cE '^(ROUND|WRITE|STORE) '; }; b=$(n); sleep 20; [ \"$(n)\" = \"$b\" ]"})
	b.add(Step{Name: "owner-lives", At: a.Name, Does: "whether the daemon of A runs on, cut off as it is: it may end by itself", Check: "owner",
		Script: "if ! grep -q ${launch_a} " + a.Launch + "; then echo unseen; elif " + b.runs(a) + " && " + b.status(a) + " | grep -q replication_lag; then echo runs; else echo ended; fi"})
	b.add(Step{Name: "approved", At: c.Name, Does: "wait for the end of the takeover", Until: true, Limit: b.Limits.Recover, Check: "finished", Script: b.status(c),
		Person: "approve what the status asks for, and carry the questions to the fence broker and its answers back (docs/lab/Runbooks/06-takeover.md, section 3, steps 4 to 6)"})
	b.add(Step{Name: "mark-over", At: at, Does: "the time once more", Script: "[ -s " + dir + "/over" + b.nth() + " ] || date +%s.%N >" + dir + "/over" + b.nth()})
	b.add(Step{Name: "writer-before", At: at, Does: "how far the client of C is", Check: "count", Script: "grep -c '^ROUND ' " + dir + "/writer" + b.nth() + ".said"})
	b.add(Step{Name: "writer-goes-on", At: at, Does: "the client of C goes on, on the same mount", Until: true, Check: "up", Script: lives(dir+"/writer"+b.nth()+".said") + `[ "$(grep -c '^ROUND ' ` + dir + "/writer" + b.nth() + `.said)" -ge $((${rounds} + 5)) ] && echo up`})
	b.endsWriter()
	b.add(Step{Name: "holder-whole", At: at, Does: "what the client of A was told of is there, and nothing was told too late", Judge: true,
		Script: `[ $(($(pgrep -c -g $(cat ` + said + `.pid)) + $(grep -c '^FAILSTORE 0 SIGBUS ' ` + said + `))) -ge 4 ] || { echo "the client of A had ended" >&2; exit 1; }; ` + b.holderWhole()})
	b.add(Step{Name: "holder-ends", At: at, Does: "end the program that hangs at the dead server, and give up its mount: no server is left that it could be ended with in order",
		Script: "p=$(cat " + said + ".pid); ! grep -qs holder.py /proc/$p/cmdline || kill -KILL -$p; ! " + mounted(dir+"/a") + " || umount -f -l " + dir + "/a"})
	b.add(Step{Name: "a-runs", At: a.Name, Does: "wait for the guest of A in a new launch, without the filter of this tool and without a daemon", Until: true, Limit: b.Limits.Return, Check: "up",
		Script: `[ -s ` + a.Launch + ` ] && ! grep -q ${launch_a} ` + a.Launch + " && ! pgrep -x homelabfs >/dev/null && ! ipfw list 2>/dev/null | grep -q " + cutRule + " && echo up",
		Person: "give the grant and start the guest of " + a.Name + " again (the same runbook, \"After it, A comes back\", steps 1 to 4). Do not start its daemon"})
	b.joins()
	b.shows = strings.TrimSpace(b.shows)
	b.add(Step{Name: "a-starts", At: a.Name, Does: "start the daemon of A", Seen: "if " + b.runs(a) + "; then echo yes; else echo no; fi", Script: b.starts(a, "log.back"+b.nth(), "")})
	for i, n := range b.Nodes[1:] {
		b.add(Step{Name: "copies-of-" + letter(i+1), At: n.Name, Does: "wait until A has all that this node wrote", Until: true, Check: "copied-" + letter(i+1), Script: b.status(n)})
	}
	b.add(Step{Name: "a-serves", At: a.Name, Does: "its daemon is still there, and its gate is open", Until: true, Check: "open", Script: b.runs(a) + " && " + b.status(a)})
	b.add(Step{Name: "holder-whole-still", At: at, Does: "the return of A changed nothing of it", Judge: true, Script: b.holderWhole()})
	b.unmounts("c")
	b.moves()
}

func (b *builder) moves() {
	b.add(Step{Name: "moved", At: here, Does: "from now on A is another node, so this run has no second takeover and no power-off", Check: "moved"})
}

func (b *builder) holderWhole() string {
	dir, n := b.Client.Dir, b.nth()
	return b.python("holder-check.py") + " " + dir + "/c/held" + n + " " + dir + "/holder" + n + ".said " + dir + "/cut" + n + " " + dir + "/stopped" + n + " " + dir + "/over" + n
}

// cut is a filter for exactly the other two nodes and etcd. It is in the memory of the guest, which the broker stops.
func (b *builder) cut() string {
	// Given again behind a half one, it begins with nothing but rules of its own.
	s := "if kldstat -qm ipfw; then if ipfw list | grep -v '^65535 allow ' | grep -qv " + cutRule + "; then echo 'this guest has a filter of its own' >&2; exit 1; fi; ipfw -q -f flush; " +
		"else kenv net.inet.ip.fw.default_to_accept=1 >/dev/null; kldload ipfw; fi; "
	rule := func(r string) { s += "ipfw -q add deny " + r + " // " + cutRule + "; " }
	for _, n := range b.Nodes[1:] {
		rule(family(n.Address) + " from any to " + n.Address)
		rule(family(n.Address) + " from " + n.Address + " to any")
	}
	check := ""
	for _, text := range b.Etcd.Endpoints {
		at := netip.MustParseAddrPort(strings.TrimPrefix(text, "https://"))
		port := itoa(int(at.Port()))
		rule("tcp from any to " + at.Addr().String() + " dst-port " + port)
		check += "! nc -z -w 2 " + at.Addr().String() + " " + port + " || exit 1; "
	}
	for _, n := range b.Nodes[1:] {
		check += "! nc -z -w 2 " + n.Address + " " + itoa(b.Port) + " || exit 1; "
	}
	return s + check + "ipfw -q add count ip from me to me // " + cutRule + "-done"
}

func family(address string) string {
	if strings.Contains(address, ":") {
		return "ip6"
	}
	return "ip4"
}

// joins brings the node of A what the takeover began with, as its own files know only the authority of before.
func (b *builder) joins() {
	a, c := b.a(), b.c()
	if b.shows == "" {
		b.shows, b.not = "A's node has the files of takeover-base", []string{"that it takes them: its daemon is started by whoever asked for this"}
	}
	b.add(Step{Name: "base", At: c.Name, Does: "C writes what the new authority began with", Check: "base", Script: b.Program + " takeover-base --config " + b.config(c) + " --volume " + b.Volume})
	for _, n := range []string{"1", "2"} {
		b.add(Step{Name: "base-" + n, At: c.Name, Does: "fetch a file of it", Keep: "base-" + n, Script: "cat " + c.Dir + "/control/${base" + n + "}"})
		b.add(Step{Name: "base-" + n + "-to-a", At: a.Name, Does: "bring it to A, beside its authority", From: "base-" + n, Script: put(a.Dir + "/control/${base" + n + "}")})
	}
}
