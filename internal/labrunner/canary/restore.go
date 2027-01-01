package canary

import (
	"strconv"
	"strings"

	"git.buetow.org/homelabfs/internal/admin"
)

const (
	gateMS, cutMS, holdMS = "30000", "30000", "120000" // the longest that a daemon takes
	shelfProgram          = "/usr/local/bin/homelabfs" // what the package of the bundle installs
)

func itoa(n int) string { return strconv.Itoa(n) }

func (b *builder) set() string { return b.derived("set" + b.nth()) }

func (s Site) snapshot(n Node, role, set string) string {
	return s.dataset(n, role) + "@" + s.tag(set)
}

func (s Site) tag(set string) string { return "hfs_canary_" + itoa(s.RunK) + "_" + set }

// restores is runbook 07, parts A and B.
func (b *builder) restores() error {
	k := *b.Keep
	a, at, dir, set := b.a(), b.Client.Name, b.Client.Dir, b.set()
	b.shows = "a snapshot set of the three nodes was taken while they ran, sealed with a key that no node has, and kept with its recovery bundle on another machine; the daemon forgot it; and there every file came back with contents, owners, modes, " +
		"times and links as the client saw them, by the programs of the bundle alone; another signer and a changed package were refused"
	b.not = []string{"that the store lives through the loss of the hosts: a person says where it is", "how old a set may be: nothing makes sets by itself", "a set of several volumes or with transactions"}
	tree := dir + "/c/tree" + b.nth()

	for _, p := range []Place{k.Sealer, k.Store} {
		// The directory gets its name together with a file that says whose it is, so what is there from somebody else is never taken for ours.
		own, new, mark := p.Dir+b.nth(), p.Dir+b.nth()+"."+b.Run[:8], b.Run+b.nth()
		b.add(Step{Name: "look-" + p.Name, At: p.Name, Does: "the machine has nothing of this exercise", Seen: `if [ "$(cat ` + own + `/.canary 2>/dev/null)" = ` + mark + " ]; then echo yes; else echo no; fi",
			Script: "[ ! -e " + own + " ] || { echo '" + own + " is there already' >&2; exit 1; }; mkdir -p -m 700 " + new + "; echo " + mark + " >" + new + "/.canary; mv " + new + " " + own})
	}
	b.add(Step{Name: "store-is-bare", At: k.Store.Name, Does: "the store is FreeBSD, has no HomelabFS and is no node", Script: `[ "$(uname -s)" = FreeBSD ]; [ "$(id -u)" = 0 ]; [ ! -e ` + shelfProgram + ` ] || { echo "HomelabFS is installed here. If an earlier attempt left it: pkg delete homelabfs-lab" >&2; exit 1; }; ! pgrep -x homelabfs || exit 1`})
	not := "! pgrep -x homelabfs >&2 || { echo 'a daemon runs here' >&2; exit 1; }"
	for _, n := range b.Nodes {
		not += "; [ ! -e " + b.config(n) + " ] || { echo 'this is a node' >&2; exit 1; }"
	}
	b.add(Step{Name: "sealer-is-apart", At: k.Sealer.Name, Does: "the sealer is no node", Script: not})
	b.mounts("ac")
	b.file("program-tree", at, "what the set is to have", dir+"/tree.py", treeProgram)
	b.file("program-witness", at, "the program of the witness", dir+"/witness.py", witnessProgram)
	b.file("program-write", at, "a write behind the set", dir+"/write.py", writeProgram)
	b.add(Step{Name: "tree", At: at, Does: "make files of every kind through C", Seen: seen(tree),
		Script: "rm -rf " + tree + ".new; mkdir " + tree + ".new; python3 " + dir + "/tree.py " + tree + ".new; mv " + tree + ".new " + tree + "; sync -f " + dir + "/c"})
	b.add(Step{Name: "oracle", At: at, Does: "the client writes down all that it sees, and nobody writes from here until the set is held", Keep: "oracle", Check: "oracle", Script: "python3 " + dir + "/witness.py " + dir + "/c"})

	b.add(Step{Name: "allowlist", At: here, Does: "write down the nine datasets with their GUIDs: nothing else may be held", Keep: "allowlist", Check: "allowlist"})
	for i, n := range b.Nodes {
		b.add(Step{Name: "allowlist-" + letter(i), At: n.Name, Does: "bring it to the node", From: "allowlist",
			Script: "mkdir -p -m 700 " + b.work(n) + " " + b.work(n) + "/held; " + put(b.work(n)+"/allow.json")})
	}
	snap := b.Program + " snapshot "
	b.add(Step{Name: "barrier", At: a.Name, Does: "A holds all writes and makes a cut", Seen: snap + "status --config " + b.config(a) + " --set " + set + " | grep -q '\"phase\"' && echo yes || echo no",
		Script: snap + "barrier --config " + b.config(a) + " --set " + set + " --closure ${closure} --allowlist " + b.work(a) + "/allow.json --plan-sha256 ${plan} --expected-authority-sha256 ${authority} --gate-ms " + gateMS + " --cut-ms " + cutMS + " --hold-ms " + holdMS})
	status := snap + "status --config " + b.config(a) + " --set " + set
	b.add(Step{Name: "held", At: a.Name, Does: "wait until the cut is there", Until: true, Limit: 60, Check: "held", Keep: "held", Script: status})
	for i, n := range b.Nodes {
		held := b.work(n) + "/held"
		b.add(Step{Name: "hold-" + letter(i), At: n.Name, Does: "snapshot and hold the three datasets of the node", From: "held", Keep: "acks-" + letter(i), Group: "hold",
			Script: put(b.work(n)+"/status.json") + "; " + snap + "hold --config " + b.config(n) + " --set " + set + " --allowlist " + b.work(n) + "/allow.json --out " + held + " --status " + b.work(n) + "/status.json >/dev/null; tar -C " + held + " -cf - ."})
	}
	for i := range b.Nodes[1:] {
		b.add(Step{Name: "acks-" + letter(i+1), At: a.Name, Does: "bring to A what the node holds", From: "acks-" + letter(i+1), Script: unpacks(b.work(a)+"/acks", "-xf")})
	}
	b.add(Step{Name: "acknowledge", At: a.Name, Does: "tell A, which lets writes go on behind the ninth", Limit: 120,
		Script: "n=0; for f in " + b.work(a) + "/held/*.ack.json " + b.work(a) + "/acks/*.ack.json; do " + snap + "hold-ack --config " + b.config(a) + " --set " + set + " --ack $f >/dev/null; n=$((n + 1)); done; [ $n = 9 ]"})
	b.add(Step{Name: "captured", At: a.Name, Does: "the set is whole", Until: true, Limit: 180, Check: "captured", Script: status})
	b.add(Step{Name: "behind", At: at, Does: "a client writes on. This file is not in the set", Script: "timeout 120 python3 " + dir + "/write.py " + dir + "/c/behind" + b.nth()})
	b.keeps(set)
	b.forgets(set)
	b.brings()
	b.unmounts("ac")
	return nil
}

// work is where the operator's files of this exercise are on a node, on no dataset of the set.
func (b *builder) work(n Node) string { return n.Dir + "/restore" + b.nth() }

// keeps packs the held snapshots, seals them away from the nodes, and brings the set and its bundle to the store.
func (b *builder) keeps(set string) {
	k := *b.Keep
	sealer, store := k.Sealer.Dir+b.nth(), k.Store.Dir+b.nth()
	for i, n := range b.Nodes {
		papers := ""
		if i == 0 {
			papers = " --papers"
		}
		own := b.work(n) + "/own"
		b.add(Step{Name: "pack-" + letter(i), At: n.Name, Does: "read the held snapshots into archives", Limit: b.Limits.Settle, Keep: "packs-" + letter(i),
			// An earlier try may still be at work there, so each has a directory of its own until it is whole.
			Script: "t=" + own + ".$$; [ -d " + own + " ] || { mkdir -m 700 $t; " + b.Program + " snapshot pack --config " + b.config(n) + " --set " + set + " --allowlist " + b.work(n) + "/allow.json --entries " + b.work(n) + "/held --out $t" + papers +
				" >&2; [ -d " + own + " ] || mv $t " + own + "; }; tar -C " + own + " -cf - ."})
		b.add(Step{Name: "packs-" + letter(i), At: k.Sealer.Name, Does: "bring them to the sealer", From: "packs-" + letter(i), Script: unpacks(sealer+"/packs", "-xf")})
	}
	p := k.Sealer.Program
	b.add(Step{Name: "signer", At: k.Sealer.Name, Does: "make the key of this set. It stays on the sealer", Check: "signer",
		Script: "umask 077; cd " + sealer + "; [ -s signer.json ] || { rm -f key signer.part; " + p + " snapshot key --out " + sealer + "/key >signer.part; mv signer.part signer.json; }; cat signer.json"})
	b.add(Step{Name: "seal", At: k.Sealer.Name, Does: "check that the volume comes back out of them, and sign", Limit: b.Limits.Settle,
		Script: "cd " + sealer + "; [ -d set ] || { rm -rf set.part; " + p + " snapshot seal --set " + set + " --packs " + sealer + "/packs --key " + sealer + "/key --destination " + k.Store.Name + " --out " + sealer + "/set; }"})
	b.add(Step{Name: "papers", At: k.Sealer.Name, Does: "a place for the files of the bundle", Script: "mkdir -p -m 700 " + sealer + "/in"})
	files, without := "", ""
	paper := func(role, name string, s Step) {
		s.Name, s.At, s.Script = "paper-"+name, k.Sealer.Name, put(sealer+"/in/"+name)
		b.add(s)
		files += " --file " + role + "=" + sealer + "/in/" + name
	}
	for i, f := range k.Files {
		paper(f.Role, f.Role+"-"+itoa(i)+"-"+base(f.Path), Step{Does: "a file of this machine for the bundle", File: &f})
	}
	for i, n := range b.Nodes {
		config, _ := b.configText(n) // deploys would have failed
		paper("config", "node-"+letter(i)+".json", Step{Does: "the configuration of a node", Text: config})
	}
	b.add(Step{Name: "fetch-ca", At: b.a().Name, Does: "the certificate that the nodes know etcd by", Keep: "ca", Script: "cat " + b.Etcd.CA})
	paper("trust", "etcd-ca.pem", Step{Does: "bring it", From: "ca"})
	paper("oracle", "oracle.json", Step{Does: "what the client saw", From: "oracle"})
	for _, w := range k.Without {
		without += " --without " + w.Role + "=" + w.Reason
	}
	b.add(Step{Name: "bundle", At: k.Sealer.Name, Does: "make the bundle that a person needs who knows nothing", Limit: b.Limits.Settle, Check: "sums",
		Script: "umask 077; cd " + sealer + "; [ -s bundle.json ] || { rm -rf bundle bundle.part; " + p + " snapshot bundle --set-dir " + sealer + "/set --key " + sealer + "/key --out " + sealer + "/bundle" + files + without + " >bundle.new; mv bundle.new bundle.json; }; cat bundle.json"})
	b.add(Step{Name: "fetch-shelf", At: k.Sealer.Name, Does: "fetch the set and the bundle, and not the key", Keep: "shelf", Script: "tar -C " + sealer + " -cf - set bundle"})
	b.add(Step{Name: "shelf", At: k.Store.Name, Does: "bring them to the store", From: "shelf", Script: unpacks(store, "-xpf")})
}

// forgets lets A forget the set, once the copy in the store was checked there.
func (b *builder) forgets(set string) {
	k, a := *b.Keep, b.a()
	sealer, store, r := k.Sealer.Dir+b.nth(), k.Store.Dir+b.nth(), k.Recovery
	sums := ` && [ "$(sha256 -q SHA256SUMS)" = ${sums} ] && sha256sum -c SHA256SUMS >/dev/null`
	b.add(Step{Name: "sums", At: k.Store.Name, Does: "compare the bundle with what a person wrote down, without a program of ours", Judge: true, Script: "cd " + store + "/bundle" + sums})
	b.add(Step{Name: "forged", At: k.Store.Name, Does: "a bundle with one line more in its package does not pass that", Judge: true,
		Script: "cd " + store + "; rm -rf forged; cp -R bundle forged; for f in forged/files/package/*; do echo x >>$f; done; cd forged; if true" + sums + "; then exit 1; fi; cd ..; rm -rf forged"})
	b.add(Step{Name: "install", At: k.Store.Name, Does: "install the package of the bundle", Script: "[ -x " + shelfProgram + " ] || pkg add " + store + "/bundle/files/package/*.pkg >/dev/null; [ \"$(sha256 -q " + shelfProgram + ")\" = " + b.SHA256 + " ] || { echo 'the package has another program than the nodes' >&2; exit 1; }"})
	check := shelfProgram + " snapshot bundle-check --bundle " + store + "/bundle --set-dir " + store + "/set --signer "
	b.add(Step{Name: "bundle-check", At: k.Store.Name, Does: "only now there is a backup", Judge: true, Limit: b.Limits.Settle, Script: check + "${signer}"})
	b.add(Step{Name: "wrong-signer", At: k.Store.Name, Does: "the key of somebody else does not pass", Judge: true, Limit: b.Limits.Settle, Script: "if " + check + b.SHA256 + " >/dev/null 2>&1; then exit 1; fi"})
	b.add(Step{Name: "release-request", At: k.Sealer.Name, Does: "write the request that lets A forget the set", Keep: "release", Limit: b.Limits.Settle,
		Script: "cd " + sealer + "; [ -s release ] || " + k.Sealer.Program + " snapshot release-request --mode DISCARD --closure ${closure} --set " + set + " --expected-authority-sha256 ${authority} --set-dir " + sealer + "/set --signer ${signer} --out " + sealer + "/release >&2; cat release"})
	request := r.Ask + "/release" + b.nth()
	b.add(Step{Name: "release", At: a.Name, Does: "the recovery administrator sends it", From: "release",
		Script: put(request) + "; chown " + r.User + " " + request + "; chroot -u " + r.User + " -g " + r.User + " / " + b.Program + " recovery --socket " + r.Dir + "/" + admin.RecoverySocket + " --daemon-uid 0 --request " + request})
	b.add(Step{Name: "forgotten", At: a.Name, Does: "A keeps nothing for the set any more", Until: true, Check: "forgotten", Script: b.Program + " snapshot status --config " + b.config(a) + " --set " + set})
	b.add(Step{Name: "goes-on", At: b.Client.Name, Does: "clients notice nothing", Script: "timeout 120 python3 " + b.Client.Dir + "/write.py " + b.Client.Dir + "/a/forgotten" + b.nth()})
}

// brings gets the files back on the store, and compares them with the client's list.
func (b *builder) brings() {
	k := *b.Keep
	store := k.Store.Dir + b.nth()
	b.add(Step{Name: "files", At: k.Store.Name, Does: "bring the files back", Limit: b.Limits.Settle, Script: "[ -d " + store + "/out ] || { rm -rf " + store + "/out.part; " + shelfProgram + " snapshot files --owners --set-dir " + store + "/set --signer ${signer} --out " + store + "/out; }"})
	b.add(Step{Name: "fetch-files", At: k.Store.Name, Does: "fetch them by the tar of the system", Keep: "files", Script: "tar -C " + store + "/out/files --format pax -cf - ."})
	b.add(Step{Name: "compare", At: here, Does: "every name is there as the client saw it, and none more", Judge: true, Check: "compare"})
	b.add(Step{Name: "no-packs", At: k.Sealer.Name, Does: "the archives have the files in clear, and the set has them too", Script: "rm -rf " + k.Sealer.Dir + b.nth() + "/packs"})
	for i, n := range b.Nodes {
		b.add(Step{Name: "no-packs-" + letter(i), At: n.Name, Does: "the same on the node", Script: "rm -rf " + b.work(n) + "/own " + b.work(n) + "/own.*"})
	}
	b.add(Step{Name: "store-is-bare-again", At: k.Store.Name, Does: "take away the package that this exercise installed, for the next one",
		Script: "[ ! -e " + shelfProgram + " ] || pkg delete -fy $(pkg which -q -o " + shelfProgram + ") >/dev/null; [ ! -e " + shelfProgram + " ]"})
	b.add(Step{Name: "no-copies", At: here, Does: "the same on this machine", Check: "no-copies"})
}

func base(path string) string { return path[strings.LastIndexByte(path, '/')+1:] }

// removes ends the daemons and takes the datasets of this run away: each by its name and its GUID, never with what is below it.
func (b *builder) removes() {
	b.shows = "no daemon, no mount and no dataset of this run is left"
	b.not = []string{"etcd: it keeps the authority of the volume", "the kept set, its bundle and its key: they are a backup, and a person decides about it", "the empty datasets POOL/ROLE and hfs-run-K above those of this run", "the directories of the run: the logs and configurations in them are evidence"}
	dir := b.Client.Dir
	mine := `[ "$(cat ` + dir + `/run)" = ` + b.Run + " ] || { echo '" + dir + " is not of this run' >&2; exit 1; }; "
	b.add(Step{Name: "programs-end", At: b.Client.Name, Does: "the writer of a load ends by itself", Until: true, Check: "up", Script: mine + "touch " + dir + "/stop; " + b.noProgram() + "echo up"})
	gone := mine
	for _, at := range []string{dir + "/a", dir + "/c"} {
		gone += "! " + mounted(at) + " || umount " + at + "; "
	}
	b.add(Step{Name: "client-gone", At: b.Client.Name, Does: "nothing is mounted", Script: gone + "! grep ' " + dir + "/' /proc/mounts || exit 1"})
	for i := range b.Nodes {
		n := b.Nodes[2-i]
		b.add(Step{Name: "stop-" + letter(2-i), At: n.Name, Does: "the daemon ends in order", Until: true, Check: "up", Script: b.mine(n) + "if " + b.runs(n) + "; then cmp -s " + n.Dir + "/pid " + n.Dir + "/stopping || { kill -TERM $(cat " + n.Dir + "/pid); cp " + n.Dir + "/pid " + n.Dir + "/stopping; }; sleep 2; exit 1; fi; echo up"})
	}
	for i, n := range b.Nodes {
		// What is not seen counts as gone only if this step wrote down before that it would destroy it, and the pool is there.
		s := b.mine(n) + "zfs list -H -o name " + n.Pool + " >/dev/null; cd " + n.Dir + "; "
		for _, role := range []string{"data", "journal", "control"} {
			name := b.dataset(n, role)
			s += "if zfs list -H -o name " + name + " >/dev/null 2>&1; then [ \"$(zfs get -Hp -o value guid " + name + ")\" = ${guid_" + letter(i) + "_" + role + "} ] || { echo '" + name + " is another dataset' >&2; exit 1; }; "
			for attempt := 1; attempt <= maxAttempt; attempt++ {
				set := (&builder{Site: b.Site, attempt: attempt}).set()
				snap := b.snapshot(n, role, set)
				s += "if zfs list -H -o name " + snap + " >/dev/null 2>&1; then ! zfs holds -H " + snap + " | grep -q " + b.tag(set) + " || zfs release " + b.tag(set) + " " + snap + "; zfs destroy " + snap + "; fi; "
			}
			s += "echo " + name + " >>gone; zfs destroy " + name + "; else grep -qxF " + name + " gone || { echo '" + name + " is not there, and nobody here removed it' >&2; exit 1; }; fi; "
		}
		b.add(Step{Name: "datasets-gone-" + letter(i), At: n.Name, Does: "remove the three datasets of the node, and the snapshots that this tool had made", Limit: b.Limits.Settle, Script: s + "echo gone"})
	}
}
