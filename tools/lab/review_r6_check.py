"""Own check of the run r6 (rc5): reads round.json, acks.log, acks.json, cut.json, verify.json.
Nothing of hfs-powercut's judge is used. Usage: python3 -I r6check.py EVIDENCE_DIR"""
import collections
import json
import os
import sys

E = sys.argv[1]
bad, S, points, kinds = [], collections.Counter(), collections.Counter(), collections.Counter()
W = 8
prev_left = prev_boot = None
boots, seeds, dirs = set(), set(), set()
starts_total = 0


def fail(*a):
    bad.append(" ".join(map(str, a)))
    print("   !!", *a)


def load(d, n):
    return json.load(open(os.path.join(E, d, n)))


rounds = sorted(x for x in os.listdir(E) if x.startswith("cut-"))
for d in rounds:
    n = int(d[4:])
    r, a, c, v = (load(d, x) for x in ("round.json", "acks.json", "cut.json", "verify.json"))
    jobs = {j["name"]: j for j in r["jobs"]}
    if r["number"] != n:
        fail(d, "number", r["number"])
    for j in r["jobs"]:
        if not j["resume"]:
            if j["seed"] in seeds or j["dir"] in dirs:
                fail(d, "seed or dir used twice", j["name"])
            seeds.add(j["seed"]); dirs.add(j["dir"])
    owner = {}
    for j in r["jobs"]:
        for k in ([j["name"]] if j["kind"] != "frames" else [f"{j['name']}.{i}" for i in range(j["streams"])]):
            owner[k] = j
    # --- the log, line by line
    cnt, lastA, held, dl, synced, miss, other = {}, {}, {}, [], {}, {}, collections.Counter()
    last = prev = 0
    after_point = collections.defaultdict(collections.Counter)
    raw = open(os.path.join(E, d, "acks.log")).read()
    if not raw.endswith("\n"):
        fail(d, "log ends in half a line")
    for line in raw.splitlines():
        f = line.split(" ", 4)
        t = int(f[0])
        if t < prev:
            fail(d, "time goes back", line)
        prev = last = t
        if f[2] in held:
            after_point[f[2]][f[1]] += 1
        if f[1] == "A":
            k, m = f[2], int(f[3])
            if k not in owner:
                fail(d, "unknown key", k)
            if m != cnt.get(k, 0) + 1:
                fail(d, "gap", line)
            cnt[k] = m; lastA[k] = t
        elif f[1] == "P":
            if f[3] != jobs[f[2]]["point"]:
                fail(d, "stands at another point", line)
            held[f[2]] = t
        elif f[1] == "D":
            dl.append((t, f[3]))
        elif f[1] == "S":
            synced[f[2]] = (int(f[3]), int(f[4]))
        elif f[1] in "BKNTEF":
            miss.setdefault(f[2], []).append((t, f[1], " ".join(f[3:])[:150]))
        else:
            other[f[1]] += 1
    if other:
        fail(d, "other lines", other)
    # --- log against acks.json
    if cnt != a["count"]:
        fail(d, "count differs")
    if {k: x[0] for k, x in synced.items()} != a["synced"] or {k: x[1] for k, x in synced.items()} != a["synced_through"]:
        fail(d, "synced differs", synced, a["synced"], a["synced_through"])
    if set(held) != set(a["held_ms"]):
        fail(d, "held differs", held, a["held_ms"])
    asked, gone = c["asked_ms"], c["gone_ms"]
    # --- the cut
    if c["boot_before"] == c["boot_after"] or c["boot_before"] in boots:
        fail(d, "boot")
    if prev_boot not in (None, c["boot_before"]):
        fail(d, "boot chain", prev_boot, c["boot_before"])
    if c["boot_before"] != f"{c['pid']} {c['start']}":
        fail(d, "pid cut is not the boot before")
    boots.add(c["boot_before"]); prev_boot = c["boot_after"]
    if last > gone:
        fail(d, "a line after the machine was gone", last - gone)
    if a["errors"] or a["waiting"] or a["ended_ms"] and a["ended_ms"] < asked or not a["cut_asked"] or a["ended"] != "silence":
        fail(d, "acks.json", a["errors"], a["waiting"], a["ended"], a["ended_ms"])
    for k, j in owner.items():
        if not j["resume"] and cnt.get(k, 0) < j["min_acks"]:
            fail(d, k, "not ready", cnt.get(k), j["min_acks"])
    print(f"{d}: last line {last - asked:+d} ms to the request, gone {gone - asked:+d}; lines {raw.count(chr(10))}")
    for name, t in held.items():
        after = lastA.get(name, 0) - t
        print(f"   {name:7} stood at {jobs[name]['point']:28} {asked - t} ms before the request (acks.json {a['held_ms'][name]}); last ack {after:+d} ms")
        if t > asked:
            fail(d, name, "point after the request")
        if abs((asked - t) - a["held_ms"][name]) > 400:
            fail(d, name, "held_ms does not fit")
        # Commits and trims run beside the commands: a held one may let a few pass (the
        # window is 8), but no sync of a later one may be told.
        ran = after_point[name]
        if jobs[name]["kind"] != "daemon" and (ran["S"] or ran["A"] > (W if jobs[name]["point"].startswith("storage.") else 0)):
            fail(d, name, "went on after its point", dict(ran))
    for name, x in miss.items():
        print("   miss", name, x)
    for name, j in jobs.items():
        if j["point"] and name not in held and name not in miss:
            fail(d, name, "neither held nor missed")
    # --- what the next boot found
    res = {x["job"]: x for x in v}
    if len(res) != len(v) or set(jobs) - set(res) - {"left"} or set(res) - set(jobs):
        fail(d, "results", set(jobs) ^ set(res))
    lost_control = False
    if n == 12:
        res["left"] = load(d, "left.json")
        if isinstance(res["left"], list):
            res["left"] = res["left"][0]
    for name, x in res.items():
        j = jobs[name]
        if j["kind"] == "frames":
            for s in x["streams"]:
                if s["logged"] != cnt.get(s["key"], 0):
                    fail(d, s["key"], "logged", s["logged"], cnt.get(s["key"]))
                short = s["whole"] < cnt[s["key"]] or s["missing"]
                if j["no_sync"]:
                    lost_control = short
                    print(f"   control {cnt[s['key']]} logged, {s['whole']} whole")
                    continue
                if short or x["outcome"] != "ok":
                    fail(d, s["key"], "LOST", s)
                if s["rest"] and not s["prefix"]:
                    fail(d, s["key"], "bytes that are no beginning of a frame")
                S["stream " + name] += 1
                S["torn " + name] += bool(s["rest"])
            continue
        want = prev_left if j["resume"] else cnt[name]
        starts_total += 1
        if x["logged"] != want or x["outcome"] != "ok" or x["error"] or not want <= x["at"] <= want + W or x["tail"] or x["zeros"]:
            fail(d, name, "VOLUME", {k: y for k, y in x.items() if k != "streams"}, "want", want)
        S["ahead %d" % (x["at"] - want)] += 1
        state = "reused" if x["reused"] else ("rebuilt" if x["fallback"] else "NOT SAID")
        kinds[(j["case"], j["reuse"], j["trim"], state)] += 1
        if x["unmeasured"] or x["unverified"]:
            print("   note", name, "unmeasured", repr(x["unmeasured"]), "unverified", x["unverified"])
        if j["trim"] and x["fallback"]:
            fail(d, name, "a trimmed volume with a fallback", x["fallback"])
        b = x["block"]
        if x["fallback"]:
            s = synced.get(name) if not j["resume"] else prev_synced
            print(f"   rebuilt {name}: command {b['command']}, checkpoint {b['checkpoint']}, found '{b['found']}' {b['parts']}, "
                  f"rewritten by {b['rewritten']} at frame {b['rewritten_at']}; synced: command, frame {s}")
            good = not b["error"] and b["checkpoint"] >= 1 and not b["redone"]
            if b["found"] == "at the checkpoint":
                good &= b["rewritten"] > b["checkpoint"] and b["rewritten_at"] > s[1] and b["parts"][0] <= b["checkpoint"]
            elif b["found"] == "a version since the checkpoint":
                good &= b["parts"][0] > b["checkpoint"] and (b["rewritten"] == 0 or b["rewritten_at"] > s[1])
            else:
                good = False
            if not good:
                fail(d, name, "the block is not one that the cut may take", b, s)
        elif b:
            fail(d, name, "a block without a fallback")
        if not j["point"] or name in held:
            if not (name == "left") and not x["unmeasured"]:
                S["samples " + j["case"]] += 1
                if j["point"]:
                    points[(j["case"], j["point"], )] += 1
    if not lost_control:
        fail(d, "the control lost nothing")
    # --- the daemon
    w = dl[-1]
    if a["daemon"] != {"daemon": w[1]}:
        fail(d, "last word of the daemon")
    if jobs["daemon"]["point"] == "daemon.starts":
        since = held["daemon"]
        took, s0 = [], None
        for t, word in dl:
            if t < since:
                continue
            if word == "starts":
                s0 = t
            elif s0:
                took.append(t - s0); end = t; s0 = None
        took.sort()
        med = took[(len(took) + 1) // 2 - 1]
        print(f"   daemon.starts: {len(took)} starts, median {med}, longest {took[-1]}, open {int(100 * sum(took) / (end - since))} %; "
              f"last word '{w[1]}' {asked - w[0]} ms before the request, {last - w[0]} ms before the last line of any job, "
              f"last ack of the daemon {lastA['daemon'] - w[0]:+d} ms to it")
        if w[1] == "starts":
            S["cuts in a start"] += 1
            if lastA["daemon"] > w[0]:
                fail(d, "ack after the last start")
    else:
        print(f"   daemon.trimmed: last word '{w[1]}', {cnt['daemon']} acks in all, last ack {lastA['daemon'] - held['daemon']} ms after the point, {asked - lastA['daemon']} ms before the request")
        if w[1] != "ready" or len(dl) != 2:
            fail(d, "daemon.trimmed", dl)
    prev_left, prev_synced = cnt["left"], synced.get("left")
print()
for k, x in sorted(points.items()):
    print(x, *k)
for k, x in sorted(S.items()):
    print(x, k)
for k, x in sorted(kinds.items(), key=str):
    print(x, k)
print("starts of volumes after a cut:", starts_total)
print("WRONG:", len(bad))
for b in bad:
    print("  ", b)
