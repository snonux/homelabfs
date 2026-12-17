#!/usr/bin/env python3
"""Offline d45 recall-timing join (task h45; docs/lab/D45-recall-timing-plan.md).

Workstation only, like correlate.py: it never contacts f3, Rocky or a runtime.
It reads the saved OBSERVE replies, the exporter's `forwarder/timing` copies
(f45), the guest's `recall_timing_v1` copies (f45), the d45 diagnostic step's
guest stdout.log and the sheet's OBSERVE client windows, each file named with
its SHA-256 in one inputs manifest (itself pinned by SHA-256), and writes one
exclusive 0600 JSON record plus a text table.

It implements the plan's sections 2 to 5: per-read summaries and gap classes
(OBSERVE cadence), row classes (`joined`, `unjoined`, `perturbed`, `fence`,
`inconsistent`), the field checks, the guest clock offset theta, the stage
table, the sign test, each e45 candidate's verdict and the route inputs R, P
and G, and it prints the route the rules select. Its record says
`diagnostic: true` and `acceptance: false`: it is never a zq3 or T5 record,
and controller.py and correlate.py never read it.

Inputs manifest (homelabfs-d45-recall-timing-inputs/1), all times f3
CLOCK_REALTIME microseconds since the epoch:

  {"version": ..., "run_id": "...", "f45": true|false, "g45": true|false,
   "reads": [{"label": "...", "observe": {"path", "sha256"},
              "window": {"start_us", "end_us"},          OBSERVE client window
              "exporter": {"path", "sha256"} | null,
              "guest": {"path", "sha256", "read_end_us", "skew_ppm"} | null}],
   "step": {"before": LABEL, "after": LABEL, "guest_log": {"path", "sha256"},
            "end_us": ..., "guest_read": LABEL} | null}

The guest read named by `step.guest_read` is the post-step read whose header
pair maps W (section 5); `skew_ppm` is chronyc tracking's frequency plus
residual frequency on Rocky in that SSH session.
"""
import argparse
import datetime
import hashlib
import json
import math
import os
from pathlib import Path
import re
import statistics
import sys

VERSION = "homelabfs-d45-recall-timing/1"
INPUTS_VERSION = "homelabfs-d45-recall-timing-inputs/1"
INPUT_LIMIT = 1 << 20  # One OBSERVE reply is at most 128 KiB; copies are smaller.
HEX64 = re.compile(r"[0-9a-f]{64}\Z")
CLASSES = ("joined", "unjoined", "perturbed", "fence", "inconsistent")
# ACK phase -> the recall phase row it answers (DRAINED from WAIT_DRAINED, b45).
ACK_PHASE = {"STOPPED": "RECALL", "INSTALLED_DRAIN": "INSTALL_DRAIN", "DRAINED": "WAIT_DRAINED",
             "INSTALLED_FINAL": "INSTALL_FINAL", "REOPENED": "REOPEN"}
RANKED_ACKS = ("INSTALLED_DRAIN", "INSTALLED_FINAL", "REOPENED")  # Non-STOPPED; DRAINED kept apart.
# Section 2 stages, in table order. "C+D" is one stage without f45; with
# f45 it is split into "C" (guest: arrival to ACK send) and "D" (the rest).
STAGES = ("A", "B", "C+D", "transfer", "entry", "prepare", "check", "save", "rest")
CONFIRM_SECONDS, CONFIRM_SHARE, EXCLUDE_P90 = 0.25, 0.25, 0.05
SIGN_NUMERATOR, SIGN_DENOMINATOR = 23, 30  # 23 of 30 paired rows, the same 77 % beyond.
MIN_DOMAIN_RECALLS, MIN_DIRTY_ROUNDS, MAX_INCONSISTENT = 10, 2, 0.10
THETA_MAX_WIDTH_US = 20000
EDGE_MARGIN_US = 10000
DIRTY_KINDS = ("RELEASE", "RELEASE_RESERVATION")
T5_PAGES_PER_ROUND, T5_MIN_ROUNDS, T5_READS = 64, 256, 64
FIX_LIMIT, DEADLINE_SPARE, OPTION_D_SLOT, ROUTE_MARGIN = 230, 926, 1850, 1.25
GUEST_CANDIDATES = ("7", "9")  # Confirmed: investigate the guest first.
UNROUTED = ("12", "13")  # Unknown by construction (read from the run record).
UNKNOWN_BARS = ("5", "6", "7", "9")  # Unknown: no deadline or option D (h45 review 1).
ACK_PHASES_PER_ROUND = 4  # STOPPED, INSTALLED_DRAIN, INSTALLED_FINAL, REOPENED (DRAINED apart).
MUTEX_REFUSAL_SECONDS = 0.011  # Guest sleep per exporter refusal (10-12 ms).
CLOCK_IDENTITY_SLACK_US = 1000000


class Refused(RuntimeError):
    pass


# ---------------------------------------------------------------- statistics

def median(values):
    return statistics.median(values) if values else None


def p90(values):
    """Nearest-rank 90th percentile; None for no values."""
    if not values:
        return None
    ordered = sorted(values)
    return ordered[max(0, math.ceil(0.9 * len(ordered)) - 1)]


def hist_p90_us(hist):
    """Upper bound (us) of the log2 bucket holding a histogram's 90th percentile."""
    buckets = hist.get("log2_us") or []
    count = sum(buckets)
    if not count:
        return None
    need, seen = math.ceil(0.9 * count), 0
    for index, value in enumerate(buckets):
        seen += value
        if seen >= need:
            return 0 if index == 0 else (1 << index) if index < 23 else hist.get("max_us", 1 << 22)
    return hist.get("max_us")


def sign_test(xs, ys):
    """X above Y when X > Y in at least 23/30 of n paired rows (n >= 30)."""
    pairs = [(x, y) for x, y in zip(xs, ys) if x is not None and y is not None]
    n = len(pairs)
    above = sum(1 for x, y in pairs if x > y)
    below = sum(1 for x, y in pairs if y > x)
    need = math.ceil(SIGN_NUMERATOR * n / SIGN_DENOMINATOR)
    result = None
    if n >= SIGN_DENOMINATOR:
        result = "above" if above >= need else "below" if below >= need else None
    return {"n": n, "above": above, "below": below, "need": need, "result": result}


# ---------------------------------------------------------------- inputs

def parse_utc_us(text):
    """RFC3339Nano UTC (Go time.RFC3339Nano, a literal Z) to epoch microseconds."""
    match = re.fullmatch(r"(\d{4}-\d\d-\d\dT\d\d:\d\d:\d\d)(?:\.(\d{1,9}))?Z", str(text))
    if not match:
        raise Refused("started_utc is not RFC3339Nano UTC: " + repr(text))
    moment = datetime.datetime.strptime(match[1], "%Y-%m-%dT%H:%M:%S").replace(tzinfo=datetime.timezone.utc)
    fraction = (match[2] or "").ljust(9, "0")
    return int(moment.timestamp()) * 1000000 + int(fraction) // 1000


def pinned(entry, label):
    """Bytes of one {"path", "sha256"} input, verified; refuses a mismatch."""
    if not isinstance(entry, dict) or set(entry) - {"path", "sha256", "read_end_us", "skew_ppm"} or \
            not isinstance(entry.get("path"), str) or not HEX64.fullmatch(str(entry.get("sha256"))):
        raise Refused(label + ": pinned input needs path and sha256")
    with open(entry["path"], "rb") as stream:
        raw = stream.read(INPUT_LIMIT + 1)
    if len(raw) > INPUT_LIMIT:
        raise Refused(label + ": input larger than " + str(INPUT_LIMIT))
    if hashlib.sha256(raw).hexdigest() != entry["sha256"]:
        raise Refused(label + ": pinned input changed: " + entry["path"])
    return raw


def unique(pairs):
    out = {}
    for key, value in pairs:
        if key in out:
            raise Refused("duplicate JSON key")
        out[key] = value
    return out


def fields_of(tokens):
    out = {}
    for token in tokens:
        key, _, value = token.partition("=")
        out[key] = int(value) if re.fullmatch(r"-?\d+", value) else value
    return out


def hist_of(tokens):
    value = fields_of(tokens)
    value["log2_us"] = [int(x) for x in str(value.get("log2_us", "")).split(",") if x != ""]
    return value


def ring_gaps(numbers):
    """Missing record numbers inside one ring copy (n must count up by one)."""
    return [n for a, b in zip(numbers, numbers[1:]) for n in range(a + 1, b)]


def parse_exporter(text):
    """f45 exporter `forwarder/timing`: header, counters, hists, events, end.

    A generation mismatch marks the copy torn (unusable; the sheet re-reads
    once). Ring `n` gaps are listed per event kind.
    """
    lines = [line.strip() for line in text.splitlines() if line.strip()]
    if not lines or not lines[0].startswith("hfs9p_timing_v1 "):
        raise Refused("exporter timing copy lacks its hfs9p_timing_v1 header")
    header = fields_of(lines[0].split()[1:])
    out = {"generation": header.get("generation"), "realtime_us": header.get("realtime_us"),
           "monotonic_us": header.get("monotonic_us"), "counters": {}, "hists": {},
           "events": {"long_hold": [], "order_hold": [], "wait_event": []}, "end_generation": None}
    for line in lines[1:]:
        kind, *rest = line.split()
        if kind == "counter" and len(rest) >= 2:
            out["counters"][rest[0]] = int(rest[1])
        elif kind == "hist" and rest:
            out["hists"][rest[0]] = hist_of(rest[1:])
        elif kind == "event" and rest and rest[0] in out["events"]:
            out["events"][rest[0]].append(fields_of(rest[1:]))
        elif kind == "end":
            out["end_generation"] = fields_of(rest).get("generation")
    out["torn"] = out["generation"] is None or out["generation"] != out["end_generation"]
    out["gaps"] = {kind: ring_gaps([event["n"] for event in events])
                   for kind, events in out["events"].items()}
    return out


def parse_guest(text):
    """f45 guest `recall_timing_v1`: header, hists, records, `end records=N`."""
    lines = [line.strip() for line in text.splitlines() if line.strip()]
    if not lines or not lines[0].startswith("hfs_recall_timing_v1 "):
        raise Refused("guest timing copy lacks its hfs_recall_timing_v1 header")
    header = fields_of(lines[0].split()[1:])
    out = {"records": header.get("records"), "failed": header.get("failed", 0),
           "retries": header.get("retries", 0), "realtime_us": header.get("realtime_us"),
           "monotonic_us": header.get("monotonic_us"), "hists": {}, "rows": [], "end_records": None}
    for line in lines[1:]:
        kind, *rest = line.split()
        if kind == "hist" and rest:
            out["hists"][rest[0]] = hist_of(rest[1:])
        elif kind == "record":
            out["rows"].append(fields_of(rest))
        elif kind == "end":
            out["end_records"] = fields_of(rest).get("records")
    out["complete"] = out["records"] is not None and out["records"] == out["end_records"]
    out["gaps"] = ring_gaps([row["n"] for row in out["rows"]])
    return out


# ---------------------------------------------------------------- OBSERVE reads

def history_of(reply):
    controller = ((reply.get("evidence") or {}).get("controller") or {})
    history, timings = controller.get("recalls"), controller.get("recall_timings")
    if not isinstance(history, dict) or not isinstance(history.get("recalls"), list) or \
            type(history.get("total")) is not int:
        raise Refused("OBSERVE reply without the controller recall history")
    return history, timings if isinstance(timings, dict) else None


def summarize_read(label, raw):
    """One OBSERVE read: section sizes, seq ranges, K_eff and self-checks (rule 6)."""
    reply = json.loads(raw, object_pairs_hook=unique)
    history, timings = history_of(reply)
    records = {row["seq"]: row for row in history["recalls"]}
    entries = timings.get("records", []) if timings else []
    held = {entry["seq"]: entry for entry in entries}
    total = history["total"]
    summary = {"label": label, "reply_bytes": len(raw), "total": total,
               "records_seq": [min(records), max(records)] if records else None,
               "records_omitted": history.get("omitted", 0),
               "timings_bytes": len(json.dumps(timings, separators=(",", ":"))) if timings else 0,
               "entries": len(entries), "k_eff": len(entries),
               "omitted": timings.get("omitted") if timings else None,
               "oldest_seq": timings.get("oldest_seq") if timings else None,
               "self_check": "ok", "findings": [], "perturbed_seqs": []}
    seqs = [entry["seq"] for entry in entries]
    # Rule 6: a recall that starts between c45's two copies shows as entries
    # above the records' total (and shifts omitted by as many): not a quiet
    # read, so `perturbed`, never a finding against c45.
    above = [seq for seq in seqs if seq > total]
    summary["perturbed_seqs"] = above
    problems = []
    if timings is None:
        problems.append("no recall_timings section")
    else:
        oldest = timings.get("oldest_seq")
        if seqs and (oldest != seqs[0] or oldest != min(seqs)):
            problems.append("oldest_seq differs from the first and smallest held seq")
        if not seqs and oldest != 0:
            problems.append("oldest_seq not 0 with no entries")
        if any(b != a + 1 for a, b in zip(seqs, seqs[1:])):
            problems.append("held timings seqs not contiguous")
        ring = len(records) + summary["records_omitted"] + len(above)
        if timings.get("omitted") != ring - len(entries):
            problems.append("omitted differs from ring records minus entries held")
    if problems:
        summary["self_check"], summary["findings"] = "inconsistent", problems
    elif above:
        summary["self_check"] = "perturbed"
        summary["findings"] = ["not a quiet read: timings entries above total " + str(above)]
    return summary, records, held


def gap_classes(reads):
    """Rules 1-5 per pair of consecutive reads: seq -> (class, reason) and findings."""
    classes, findings, previous_total = {}, [], 0
    for index, (summary, records, held) in enumerate(reads):
        total = summary["total"]
        if total < previous_total:
            findings.append("total went down at read " + summary["label"] + ": new controller epoch")
            previous_total = total
            continue
        oldest = summary["oldest_seq"] or 0
        for seq in range(previous_total + 1, total + 1):
            if seq not in records:
                classes.setdefault(seq, ("unjoined", "record evicted"))
            elif seq not in held:
                if seq < oldest or not held:
                    classes.setdefault(seq, ("unjoined", "timings evicted"))
                else:
                    classes[seq] = ("inconsistent", "timings missing")
                    findings.append("timings hole at seq %d in read %s (against c45)" % (seq, summary["label"]))
        previous_total = total
    return classes, findings


def select_recalls(reads):
    """Each seq's record and entry from the earliest read after its end holding both.

    Later reads holding both must agree on every field present in the earlier
    one (rule 7); a disagreement makes that seq inconsistent.
    """
    chosen, changed = {}, set()
    for index, (summary, records, held) in enumerate(reads):
        for seq, record in records.items():
            if record.get("outcome") == "OPEN" or seq not in held:
                continue
            if seq not in chosen:
                chosen[seq] = {"read": index, "record": record, "entry": held[seq]}
                continue
            first = chosen[seq]
            if not subset(first["record"], record) or not subset(first["entry"], held[seq]):
                changed.add(seq)
    return chosen, changed


def subset(earlier, later):
    if isinstance(earlier, dict):
        return isinstance(later, dict) and all(key in later and subset(value, later[key])
                                               for key, value in earlier.items())
    if isinstance(earlier, list):
        return isinstance(later, list) and len(earlier) == len(later) and \
            all(subset(a, b) for a, b in zip(earlier, later))
    return earlier == later


# ---------------------------------------------------------------- ACK rows

def phase_start(record, ack_phase):
    name = ACK_PHASE.get(ack_phase)
    for row in record.get("phases", []):
        if row.get("phase") == name:
            return row.get("at_us", 0)
    return None


def ack_base(record, index, timing):
    """A row's identity fields, before any stage is known."""
    ack = record["acks"][index]
    return {"seq": record["seq"], "id": record["id"], "scope": record.get("scope"), "kind": record.get("kind"),
            "ack": index, "domain": ack.get("domain"), "phase": ack.get("phase"),
            "sequence": ack.get("sequence"), "at_us": ack.get("at_us"), "check_us": ack.get("check_us", 0),
            "blocked": ack.get("blocked", 0), "started_us": parse_utc_us(record["started_utc"]),
            "timing": timing, "stages": {}, "checks_failed": [], "class": "joined", "reason": None}


def ack_inputs(record, entry, index, timing, begin):
    """(reason, previous read_us, poll): reason is why the row stays unjoined, or None.

    DRAINED answers the INSTALL_DRAIN event from a separate guest worker
    (recall.go): it has no poll of its own, so no stage B; it is measured
    from the WAIT_DRAINED start (b45). One that arrived before that start
    (an early DRAINED, BLOCKED until WAIT_DRAINED) has no stage split.
    """
    ack = record["acks"][index]
    if begin is None:
        return "no phase row", None, None
    if timing == {} or not all(timing.get(name, 0) > 0 for name in ("arrive_us", "start_us", "published_us",
                                                                      "read_us")):
        return "no transport times", None, None
    previous = [other for other in record["acks"][:index] if other.get("domain") == ack.get("domain")]
    previous_read = None
    if previous:
        previous_index = record["acks"].index(previous[-1])
        previous_timing = next((t for t in entry.get("acks", []) if t.get("ack") == previous_index), {})
        previous_read = previous_timing.get("read_us")
        if previous_read is None:
            return "previous ACK without read_us", None, None
    drained = ack.get("phase") == "DRAINED"
    poll = None if drained else next((p for p in entry.get("polls", []) if p.get("domain") == ack.get("domain")
                                      and p.get("sequence") == ack.get("sequence")), None)
    if not drained and (entry.get("polls_dropped", 0) > 0 or poll is None):
        return "stage B unknown (poll missing or dropped)", None, None
    if drained and timing.get("arrive_us", 0) < begin:
        return "DRAINED arrived before WAIT_DRAINED: no stage split", None, None
    return None, previous_read, poll


def ack_row(record, entry, index, windows):
    """One ACK row: stages, field checks and its class (before guest joins).

    Within a row the class precedence is fence, then inconsistent (a field
    check), then perturbed; build() may still override the whole recall
    with inconsistent (see there).
    """
    timing = next((row for row in entry.get("acks", []) if row.get("ack") == index), {})
    row = ack_base(record, index, timing)
    begin = phase_start(record, row["phase"])
    reason, previous_read, poll = ack_inputs(record, entry, index, timing, begin)
    if reason:
        row["class"], row["reason"] = "unjoined", reason
        return row
    get = lambda name: timing.get(name, 0)
    at, recv, prepare, save = row["at_us"], get("recv_us"), get("prepare_us"), get("save_us")
    stage_a = max(0, previous_read - begin) if previous_read is not None else 0
    stage_b = (poll["at_us"] - begin) if poll is not None else 0
    gate = begin + max(stage_a, stage_b)
    stages = {"A": stage_a, "B": stage_b, "C+D": get("arrive_us") - gate,
              "transfer": get("start_us") - get("arrive_us"), "entry": recv - get("start_us"),
              "prepare": prepare, "check": row["check_us"], "save": save,
              "rest": at - (recv + prepare) - row["check_us"] - save}
    row.update(stages=stages, phase_us=at - begin, phase_start_us=begin, gate_us=gate,
               poll_us=None if poll is None else poll["at_us"])
    row["checks_failed"] = field_checks(row, timing, at)
    if record.get("fenced"):
        row["class"], row["reason"] = "fence", "record fenced"
    elif row["checks_failed"]:
        row["class"], row["reason"] = "inconsistent", "field check: " + ", ".join(row["checks_failed"])
    elif overlaps(row["started_us"], record, windows):
        row["class"], row["reason"] = "perturbed", "an OBSERVE overlapped the recall"
    return row


def field_checks(row, timing, at):
    """Section 2's field checks; each name that fails."""
    get = lambda name: timing.get(name, 0)
    failed = []
    chain = [get("arrive_us"), get("accept_us") or get("arrive_us"), get("start_us"), get("recv_us"),
             get("recv_us") + get("prepare_us"), at]
    if any(b < a for a, b in zip(chain, chain[1:])) or not at <= get("published_us") <= get("read_us"):
        failed.append("order")
    if any(value < 0 for name, value in row["stages"].items() if name != "rest"):
        failed.append("negative stage")
    if row["check_us"] + get("save_us") > at - (get("recv_us") + get("prepare_us")) or \
            get("save_encode_us") + get("save_write_us") > get("save_us"):
        failed.append("controller work over its window")
    if get("refresh_wait_us") > get("prepare_us") or \
            (timing.get("probe") == "PROBE" and get("probe_us") > get("prepare_us")):
        failed.append("prepare parts over prepare")
    if row["stages"]["rest"] < 0:
        failed.append("negative rest")
    return failed


def overlaps(start, record, windows):
    if not record.get("end_us"):
        return True  # No end: cannot show it was quiet; never ranked.
    end = start + record["end_us"]
    return any(window["start_us"] <= end and start <= window["end_us"] for window in windows)


# ---------------------------------------------------------------- guest and exporter joins

def join_guest(rows, guest_rows):
    """Attach the guest record of (session UUID, sequence, ACK) to each row."""
    index = {}
    for row in guest_rows:
        index.setdefault((row.get("session"), row.get("sequence"), row.get("ack")), []).append(row)
    for row in rows:
        found = index.get((row["domain"], row["sequence"], row["phase"]), [])
        row["guest"] = found[-1] if len(found) >= 1 else None
    return rows


def theta(rows):
    """Guest minus f3 clock offset, bounded by the joined pairs (section 3)."""
    upper, lower = [], []
    for row in rows:
        guest = row.get("guest")
        if row["class"] != "joined" or not guest or not row["stages"]:
            continue
        arrival = guest.get("arrival_real_us")
        if not arrival:
            continue
        if row.get("poll_us") is not None and row["phase"] != "DRAINED":
            upper.append(arrival - (row["started_us"] + row["poll_us"]))
        if guest.get("ack_send_us"):
            lower.append(arrival + guest["ack_send_us"] - (row["started_us"] + row["timing"]["arrive_us"]))
    if not upper or not lower:
        return {"low_us": None, "high_us": None, "width_us": None, "accepted": False, "reason": "no joined pairs"}
    low, high = max(lower), min(upper)
    width = high - low
    accepted = width >= 0 and width <= THETA_MAX_WIDTH_US
    reason = None if accepted else ("empty interval: a join or a field is wrong" if width < 0
                                    else "interval wider than 20 ms")
    return {"low_us": low, "high_us": high, "width_us": width, "accepted": accepted, "reason": reason}


def exporter_sessions(wait_events, rows):
    """Exporter session index -> session UUID, from wait_event guest cells (section 3).

    A wait_event votes when exactly one daemon ACK row of one session has its
    guest cell and arrived within 50 ms; a mapping needs 3 consistent votes and
    no contradiction.
    """
    votes = {}
    for event in wait_events:
        matches = {row["domain"] for row in rows if row.get("timing", {}).get("cell") == event.get("guest_cell")
                   and row["stages"] and abs(row["started_us"] + row["timing"].get("arrive_us", 0) -
                                             event.get("at_us", 0)) <= 50000}
        if len(matches) == 1:
            votes.setdefault(event.get("session"), []).append(matches.pop())
    mapping, contradictions = {}, []
    for index, sessions in votes.items():
        if len(set(sessions)) > 1:
            contradictions.append(index)
        elif len(sessions) >= 3:
            mapping[str(index)] = sessions[0]
    if len(set(mapping.values())) != len(mapping):
        contradictions.append("two indices for one session")
        mapping = {}
    return {"mapping": mapping, "contradictions": contradictions}


# ---------------------------------------------------------------- the diagnostic step

def guest_log_events(raw):
    return [json.loads(line, object_pairs_hook=unique) for line in raw.decode().splitlines() if line.strip()]


def step_window(events):
    """W, r, a and the alarm state from the step's guest stdout.log (section 5)."""
    replies = {}
    invokes = {}
    for event in events:
        if event.get("event") in {"invoke", "reply"}:
            target = replies if event["event"] == "reply" else invokes
            target.setdefault(event.get("operation"), []).append(event)
    for label in ("mmap", "MS_SYNC-diagnostic"):
        if len(invokes.get(label, [])) > 1 or len(replies.get(label, [])) > 1:
            raise Refused("diagnostic log labels " + label + " more than once")
    stamps = [event["monotonic_ns"] for event in events if type(event.get("monotonic_ns")) is int]
    mmap_reply = (replies.get("mmap") or [None])[0]
    sync_reply = (replies.get("MS_SYNC-diagnostic") or [None])[0]
    terminal = events[-1] if events and events[-1].get("event") == "terminal" else {}
    alarm = (sync_reply is None or sync_reply.get("errno") != 0 or terminal.get("syscall_success") is not True)
    out = {"alarm": alarm, "last_stamp_ns": max(stamps) if stamps else None,
           "w_start_ns": mmap_reply["monotonic_ns"] if mmap_reply and mmap_reply.get("errno") == 0 else None,
           "w_end_ns": None if alarm else sync_reply["monotonic_ns"]}
    admitted = [event["monotonic_ns"] for event in events if event.get("event") == "admitted"]
    out["a_s"] = (admitted[0] - stamps[0]) / 1e9 if admitted and stamps else 0.0
    opened = (invokes.get("open-cross-domain") or [None])[0]
    read = (replies.get("pread") or [None])[0]
    out["r_s"] = (read["monotonic_ns"] - opened["monotonic_ns"]) / 1e9 if opened and read and \
        read.get("errno") == 0 else 0.0
    if out["w_start_ns"] is not None and out["w_end_ns"] is not None:
        out["w_s"] = (out["w_end_ns"] - out["w_start_ns"]) / 1e9
    else:
        out["w_s"] = None
    return out


def clock_identity(header, window, step_end_us, read_end_us):
    """The post-step header's monotonic_us lies after the step's last stamp and
    within the f3 time from the step's end to the read's end plus 1 s."""
    last_us = window["last_stamp_ns"] // 1000 if window["last_stamp_ns"] is not None else None
    mono = header.get("monotonic_us")
    if last_us is None or mono is None:
        return False
    return last_us < mono and mono - last_us <= (read_end_us - step_end_us) + CLOCK_IDENTITY_SLACK_US


def would_be_dirty(record):
    return (record.get("outcome") == "COMPLETED" and record.get("kind") in DIRTY_KINDS and
            record.get("scope") == "ALL")


def classify_step(records, total_before, total_after, w0_us, w1_us, margin_us):
    """Each step seq in exactly one class: dirty, excluded, ambiguous or evicted.

    Only a recall that would be a dirty round (a completed all-domain
    RELEASE or RELEASE_RESERVATION) can be ambiguous at W's edge; any other
    recall there is excluded (h45 review 1), so the "with ambiguous" R and P
    never count a DOMAIN or CALL_CONFLICT recall.
    """
    classes = {"dirty": [], "excluded": [], "ambiguous": [], "evicted": []}
    listed = []
    for seq in range(total_before + 1, total_after + 1):
        record = records.get(seq)
        if record is None:
            classes["evicted"].append(seq)
            continue
        start = parse_utc_us(record["started_utc"])
        near = abs(start - w0_us) <= margin_us or (w1_us is not None and abs(start - w1_us) <= margin_us)
        inside = start > w0_us and (w1_us is None or start < w1_us)
        if near and would_be_dirty(record):
            cls, why = "ambiguous", "start within the margin of W's edge"
        elif near:
            cls, why = "excluded", "at W's edge, not a dirty round"
        elif not inside:
            cls, why = "excluded", "before W" if start < w0_us else "after W"
        elif would_be_dirty(record):
            cls, why = "dirty", "completed all-domain release drain in W"
        else:
            cls, why = "excluded", "in W, not a dirty round (%s %s %s)" % (
                record.get("kind"), record.get("scope"), record.get("outcome"))
        classes[cls].append(seq)
        listed.append({"seq": seq, "class": cls, "why": why, "kind": record.get("kind"),
                       "scope": record.get("scope"), "outcome": record.get("outcome"),
                       "start_us": start, "end_us": record.get("end_us")})
    outside = sorted(seq for seq in records if seq > total_after)
    return classes, listed, outside


def completeness(classes, total_before, total_after, outside=()):
    """The total delta equals k_held + excluded + ambiguous + evicted, each seq once."""
    seqs = [seq for values in classes.values() for seq in values]
    expected = set(range(total_before + 1, total_after + 1))
    return (len(seqs) == len(set(seqs)) and set(seqs) == expected and
            len(seqs) == total_after - total_before and not list(outside))


def projected(k, w_s, r_s, a_s):
    """P = max(256, 64 k) x W / k + 64 r + a; None below two rounds."""
    if k is None or k < MIN_DIRTY_ROUNDS or w_s is None:
        return None, None
    rounds = max(T5_MIN_ROUNDS, T5_PAGES_PER_ROUND * k)
    r_per_round = w_s / k
    return r_per_round, rounds * r_per_round + T5_READS * r_s + a_s


# ---------------------------------------------------------------- candidates

def verdict(metric_median, metric_p90, phase_median, confirm_extra=False, exclude_extra=True):
    if metric_median is None:
        return "unknown"
    confirmed = metric_median >= CONFIRM_SECONDS or (phase_median and metric_median >= CONFIRM_SHARE * phase_median)
    if confirmed or confirm_extra:
        return "confirmed"
    if metric_p90 is not None and metric_p90 <= EXCLUDE_P90 and exclude_extra:
        return "excluded"
    return "minor"


def seconds(values):
    return [value / 1e6 for value in values if value is not None]


def daemon_verdicts(ranked, dirty_saves, sign, phase_med):
    """Candidates 1, 2, 2a, 3 and 4 (daemon stages)."""
    col = lambda f: seconds([f(row) for row in ranked])
    out = {}
    probe = col(lambda r: r["timing"].get("probe_us", 0) + r["timing"].get("refresh_wait_us", 0))
    two = sum(1 for r in ranked if r["timing"].get("probes", 0) == 2)
    prepare_p90 = p90(col(lambda r: r["timing"].get("prepare_us", 0)))
    probe_p90 = p90(col(lambda r: r["timing"].get("probe_us", 0)))
    out["1"] = verdict(median(probe), None, phase_med, confirm_extra=bool(ranked) and two >= 0.25 * len(ranked))
    if out["1"] != "confirmed" and ranked and prepare_p90 is not None and prepare_p90 <= EXCLUDE_P90 and \
            probe_p90 <= EXCLUDE_P90:
        out["1"] = "excluded"
    durability = col(lambda r: sum(r["stages"][s] for s in ("transfer", "entry", "save", "check", "rest")))
    out["2"] = verdict(median(durability), p90(durability), phase_med)
    out["2a"] = save_verdict(dirty_saves)
    a, b = col(lambda r: r["stages"]["A"]), col(lambda r: r["stages"]["B"])
    a_over_b = sign.get(("A", "B"), {}).get("result")
    out["3"] = "confirmed" if median(a) is not None and median(a) >= CONFIRM_SECONDS and a_over_b == "above" \
        else "excluded" if p90(a) is not None and p90(a) <= EXCLUDE_P90 else "minor" if a else "unknown"
    out["4"] = "confirmed" if median(b) is not None and median(b) >= CONFIRM_SECONDS and a_over_b == "below" \
        else "excluded" if p90(b) is not None and p90(b) <= EXCLUDE_P90 else "minor" if b else "unknown"
    return out


def save_verdict(dirty_saves):
    """Candidate 2a: the dirty rounds' saves at T5's ledger size."""
    if dirty_saves is None:
        return "unknown"
    big = [save for save in dirty_saves if save["bytes"] > 1000000]
    others = [save for save in dirty_saves if save is not (big[0] if big else None)]
    save_med = median([save["us"] / 1e6 for save in dirty_saves])
    if (save_med is not None and save_med >= 0.1) or len(big) > 1:
        return "confirmed"
    if all(save["bytes"] < 1000000 and save["us"] <= 50000 for save in others):
        return "excluded"
    return "minor"


def guest_verdicts(ranked, stopped, phase_med):
    """Candidates 7 (STOPPED quiesce wait) and 9 (guest kernel work)."""
    stop_rows = [r for r in stopped if r.get("guest")]
    stop_wait = seconds([r["guest"].get("stop_wait_us", 0) for r in stop_rows])
    gap = (median(seconds([r["phase_us"] for r in stopped])) or 0) - (phase_med or 0)
    if stop_wait and gap > 0 and median(stop_wait) >= 0.5 * gap:
        seven = "confirmed"
    else:
        seven = "excluded" if stop_wait and p90(stop_wait) <= EXCLUDE_P90 else "minor" if stop_wait else "unknown"
    work = seconds([r["guest"].get("ack_send_us", 0) - r["guest"].get("stop_wait_us", 0)
                    for r in ranked if r.get("guest")])
    return seven, verdict(median(work), p90(work), None) if work else "unknown"


def candidates(ranked, stopped, rows_all, exporter, guest_present, dirty_saves, phase_saves, sign):
    """Section 4's table, one verdict per candidate; unknown when its data is missing."""
    phase_med = median(seconds([row["phase_us"] for row in ranked]))
    out = daemon_verdicts(ranked, dirty_saves, sign, phase_med)
    out["5"], out["6"] = exporter_verdicts(exporter, rows_all, ranked)
    out["7"], out["9"] = guest_verdicts(ranked, stopped, phase_med) if guest_present else ("unknown", "unknown")
    retried = [r for r in ranked if r["timing"].get("retries", 0) >= 1]
    if ranked and not retried:
        out["8"] = "excluded"
    elif ranked and len(retried) >= 0.25 * len(ranked):
        slower = (median(seconds([r["phase_us"] for r in retried])) or 0) - \
            (median(seconds([r["phase_us"] for r in ranked if r not in retried])) or 0)
        out["8"] = "confirmed" if slower >= 0.1 else "minor"
    else:
        out["8"] = "minor" if ranked else "unknown"
    advance = seconds(phase_saves)
    out["10"] = ("confirmed" if median(advance) is not None and median(advance) >= 0.1 else
                 "excluded" if p90(advance) is not None and p90(advance) <= EXCLUDE_P90 else
                 "minor" if advance else "unknown")
    out["11"] = "confirmed" if sum(row["blocked"] for row in rows_all) > 0 else "excluded"
    out["12"] = out["13"] = "unknown"  # probe_retries and journal frames: read from the run record.
    return out


def exporter_verdicts(exporter, rows_all, ranked):
    if exporter is None:
        return "unknown", "unknown"
    phases = max(1, len(rows_all))
    refusals = exporter["refusals"] * MUTEX_REFUSAL_SECONDS / phases
    hold = exporter["hists"].get("mutex_hold_worker", {})
    fsync = sum(exporter["hists"].get(name, {}).get("sum_us", 0) for name in ("ledger_fsync_file", "ledger_fsync_dir"))
    hold_p90 = hist_p90_us(hold)
    if refusals >= CONFIRM_SECONDS or (hold_p90 is not None and hold_p90 >= 50000 and
                                       fsync >= 0.5 * hold.get("sum_us", 0) > 0):
        five = "confirmed"
    else:
        five = "excluded" if refusals <= EXCLUDE_P90 else "minor"
    counters = exporter["counters"]
    long_holds = [event for event in exporter["events"]["order_hold"] if event.get("duration_us", 0) >= 250000 and
                  any(row["phase_us"] >= 1500000 and row["started_us"] + row["gate_us"] <= event.get("at_us", 0) <=
                      row["started_us"] + row["timing"]["arrive_us"] for row in ranked)]
    if counters.get("order_hold_end_expired", 0) > 0 or long_holds:
        six = "confirmed"
    elif counters.get("order_hold_started", 0) == 0 or exporter["hists"].get("order_hold", {}).get("max_us", 0) <= 50000:
        six = "excluded"
    else:
        six = "minor"
    return five, six


# ---------------------------------------------------------------- the record

def load_inputs(manifest):
    """Verify and parse every pinned input of the manifest."""
    if not isinstance(manifest, dict) or manifest.get("version") != INPUTS_VERSION or \
            not isinstance(manifest.get("reads"), list) or not manifest["reads"]:
        raise Refused("inputs manifest version/reads")
    reads, windows, exporters, guests = [], [], [], {}
    for item in manifest["reads"]:
        label = item["label"]
        summary, records, held = summarize_read(label, pinned(item["observe"], label + " OBSERVE"))
        reads.append((summary, records, held))
        windows.append({"label": label, "start_us": item["window"]["start_us"], "end_us": item["window"]["end_us"]})
        if item.get("exporter"):
            exporters.append((label, parse_exporter(pinned(item["exporter"], label + " exporter").decode())))
        if item.get("guest"):
            guests[label] = (parse_guest(pinned(item["guest"], label + " guest").decode()), item["guest"])
    step = manifest.get("step")
    log = guest_log_events(pinned(step["guest_log"], "step guest log")) if step else None
    return reads, windows, exporters, guests, log


def exporter_summary(exporters):
    """Counters over the run (last minus first usable copy) and the newest hists."""
    usable = [(label, copy) for label, copy in exporters if not copy["torn"]]
    torn = [label for label, copy in exporters if copy["torn"]]
    if not usable:
        return None, {"torn": torn, "gaps": {}}
    first, last = usable[0][1], usable[-1][1]
    refusals = sum(last["counters"].get(n, 0) - (first["counters"].get(n, 0) if len(usable) > 1 else 0)
                   for n in ("mutex_refused_send", "mutex_refused_fetch"))
    events = {kind: {} for kind in ("long_hold", "order_hold", "wait_event")}
    for _, copy in usable:
        for kind, rows in copy["events"].items():
            for row in rows:
                events[kind][row["n"]] = row
    gaps = {kind: ring_gaps(sorted(rows)) for kind, rows in events.items()}
    merged = {"refusals": max(0, refusals), "counters": last["counters"], "hists": last["hists"],
              "events": {kind: [rows[n] for n in sorted(rows)] for kind, rows in events.items()}}
    return merged, {"torn": torn, "gaps": gaps}


def guest_summary(guests):
    rows, findings, labels = {}, [], []
    for label, (copy, _) in guests.items():
        labels.append(label)
        if not copy["complete"]:
            findings.append("guest copy %s: records=N differs from end records=N" % label)
            continue
        if copy["failed"]:
            findings.append("guest copy %s: failed=%d" % (label, copy["failed"]))
        for row in copy["rows"]:
            rows[row["n"]] = row
    return [rows[n] for n in sorted(rows)], {"gaps": ring_gaps(sorted(rows)), "findings": findings, "reads": labels}


def joined_rows(reads, windows):
    """Every chosen recall's ACK rows, with the per-recall overrides of rules 6 and 7.

    A recall whose fields changed between reads, or taken from a read that
    failed a self-check, or whose seq is a timings hole, has every row
    `inconsistent`, whatever its row class was (fence included). A recall
    taken from a non-quiet read has its joined rows `perturbed`.
    """
    classes, findings = gap_classes(reads)
    chosen, changed = select_recalls(reads)
    inconsistent_reads = {index for index, (summary, _, _) in enumerate(reads) if summary["self_check"] == "inconsistent"}
    perturbed_seqs = {seq for summary, _, _ in reads for seq in summary["perturbed_seqs"]}
    rows = []
    for seq, picked in sorted(chosen.items()):
        record, entry = picked["record"], picked["entry"]
        recall_rows = [ack_row(record, entry, index, windows) for index in range(len(record.get("acks", [])))]
        reason = None
        if seq in changed:
            reason = "timings changed between reads"
        elif picked["read"] in inconsistent_reads:
            reason = "read failed a self-check"
        elif classes.get(seq, ("", ""))[0] == "inconsistent":
            reason = classes[seq][1]
        for row in recall_rows:
            if reason:
                row["class"], row["reason"] = "inconsistent", reason
            elif seq in perturbed_seqs and row["class"] == "joined":
                row["class"], row["reason"] = "perturbed", "taken from a read that was not quiet"
        rows.extend(recall_rows)
    return rows, classes, findings, chosen


def sufficiency_of(normal, rows, step_out):
    complete_domain = recalls_with_all_rows_joined(normal, "DOMAIN")
    share = (sum(1 for row in rows if row["class"] == "inconsistent") / len(rows)) if rows else 0.0
    out = {"domain_recalls_all_rows_joined": len(complete_domain),
           "dirty_rounds_k_held": None if not step_out else step_out["k_held"],
           "dirty_rounds_complete": None if not step_out else step_out["complete_rounds"],
           "inconsistent_share": round(share, 4)}
    out["sufficient"] = (len(complete_domain) >= MIN_DOMAIN_RECALLS and share <= MAX_INCONSISTENT and
                         step_out is not None and step_out["k_held"] >= MIN_DIRTY_ROUNDS and
                         step_out["complete_rounds"] >= MIN_DIRTY_ROUNDS)
    return out


def step_seqs_of(manifest, reads):
    step = manifest.get("step")
    if not step:
        return set()
    labels = [summary["label"] for summary, _, _ in reads]
    before, after = reads[labels.index(step["before"])][0], reads[labels.index(step["after"])][0]
    return set(range(before["total"] + 1, after["total"] + 1))


def build(manifest):
    reads, windows, exporters, guests, log = load_inputs(manifest)
    f45, g45 = manifest.get("f45") is True, manifest.get("g45") is True
    rows, classes, findings, chosen = joined_rows(reads, windows)
    guest_rows, guest_info = guest_summary(guests)
    join_guest(rows, guest_rows)
    exporter, exporter_info = exporter_summary(exporters)
    th = theta(rows)
    step_seqs = step_seqs_of(manifest, reads)
    normal = [row for row in rows if row["seq"] not in step_seqs]
    domain = [row for row in normal if row["class"] == "joined" and row["scope"] == "DOMAIN"]
    domain_ranked = [row for row in domain if row["phase"] in RANKED_ACKS]
    stopped = [row for row in domain if row["phase"] == "STOPPED"]
    stage_table, sign, ranking, ties, g_share, c_split = stages_and_ranking(domain_ranked, f45, th)
    step_out = step_inputs(manifest, reads, guests, log, th) if manifest.get("step") else None
    advance = phase_advances(picked for seq, picked in chosen.items() if seq not in step_seqs)
    verdicts = candidates(domain_ranked, stopped, rows, exporter if f45 else None, f45 and bool(guest_rows),
                          step_out["saves"] if step_out else None, advance, sign)
    sufficiency = sufficiency_of(normal, rows, step_out)
    route = choose_route(sufficiency, step_out, verdicts, stage_table, g_share, f45, g45, c_split)
    counts = {"daemon": {cls: sum(1 for row in rows if row["class"] == cls) for cls in CLASSES},
              "guest": {"joined": sum(1 for row in rows if row.get("guest")),
                        "unjoined": sum(1 for row in rows if not row.get("guest"))},
              "seq": {reason: sum(1 for cls, why in classes.values() if why == reason)
                      for reason in ("record evicted", "timings evicted", "timings missing")}}
    return {"version": VERSION, "diagnostic": True, "acceptance": False, "zq3": False, "t5": False,
            "run_id": manifest.get("run_id"), "f45": f45, "g45": g45,
            "reads": [summary for summary, _, _ in reads], "findings": findings + guest_info["findings"],
            "class_counts": counts, "theta": th, "exporter": exporter_info,
            "exporter_sessions": exporter_sessions(exporter["events"]["wait_event"], rows) if exporter else None,
            "guest": guest_info, "stages": stage_table, "ranking": ranking, "ties": ties,
            "sign_tests": [{"x": x, "y": y, **value} for (x, y), value in sorted(sign.items())],
            "candidates": verdicts, "sufficiency": sufficiency, "step": step_out, "g_share": g_share,
            "route": route,
            "rows": [{key: row.get(key) for key in ("seq", "ack", "domain", "phase", "scope", "class", "reason",
                                                    "stages", "checks_failed")} for row in rows]}


def phase_advances(picked_recalls):
    """Candidate 10: each phase row's issue_us plus the advance save that entered it."""
    out = []
    for picked in picked_recalls:
        saves = {row.get("phase"): row.get("save_us", 0) for row in picked["entry"].get("phases", [])}
        for index, phase in enumerate(picked["record"].get("phases", [])):
            if index:  # The first phase (begin) has no advance save.
                out.append(phase.get("issue_us", 0) + saves.get(index, 0))
    return out


def recalls_with_all_rows_joined(rows, scope):
    """Recalls whose STOPPED and ranked rows are all joined (DRAINED is kept apart)."""
    by_seq = {}
    for row in rows:
        if row["scope"] == scope and row["phase"] != "DRAINED":
            by_seq.setdefault(row["seq"], []).append(row)
    return sorted(seq for seq, items in by_seq.items() if items and all(row["class"] == "joined" for row in items))


def stages_and_ranking(ranked, f45, th):
    names = list(STAGES)
    columns = {name: [row["stages"][name] for row in ranked] for name in names}
    c_split = None
    if f45:
        guest_c = [row["guest"].get("ack_send_us") if row.get("guest") and th["accepted"] else None for row in ranked]
        columns["C"] = guest_c
        columns["D"] = [None if c is None else row["stages"]["C+D"] - c for c, row in zip(guest_c, ranked)]
        names += ["C", "D"]
        c_split = median(seconds(guest_c))
    phase = median(seconds([row["phase_us"] for row in ranked]))
    table = {}
    for name in names:
        values = seconds(columns[name])
        table[name] = {"median_s": median(values), "p90_s": p90(values), "n": len(values),
                       "share": (median(values) / phase) if values and phase else None}
    table["phase"] = {"median_s": phase, "p90_s": p90(seconds([row["phase_us"] for row in ranked])),
                      "n": len(ranked), "share": 1.0 if phase else None}
    sign = {}
    for x in names:
        for y in names:
            if x < y:
                sign[(x, y)] = sign_test(columns[x], columns[y])
    ranking = sorted((name for name in names if table[name]["share"] is not None),
                     key=lambda name: -table[name]["share"])
    ties = []
    for (x, y), result in sign.items():
        sx, sy = table[x]["share"], table[y]["share"]
        if sx is not None and sy is not None and result["result"] is None and \
                abs(sx - sy) <= 0.1 * max(sx, sy, 1e-12):
            ties.append([x, y])
    guest_stage = "C" if f45 and c_split is not None else "C+D"
    g_share = table[guest_stage]["share"]
    return table, sign, ranking, ties, g_share, c_split


def map_w(step, guests, window, th):
    """W in f3 time from the post-step guest header and theta; (mapping, why-not)."""
    guest_entry = guests.get(step.get("guest_read"))
    header = guest_entry[0] if guest_entry else None
    identity = bool(header) and clock_identity(header, window, step["end_us"], guest_entry[1]["read_end_us"])
    if window["w_start_ns"] is None or not th["accepted"] or not identity:
        return None, ("no mmap reply" if window["w_start_ns"] is None else
                      "theta not accepted" if not th["accepted"] else "clock identity check failed")
    offset = header["realtime_us"] - header["monotonic_us"] - (th["low_us"] + th["high_us"]) / 2
    w0 = window["w_start_ns"] / 1000 + offset
    w_end_ns = window["w_end_ns"] if window["w_end_ns"] is not None else window["last_stamp_ns"]
    w1 = None if window["alarm"] else window["w_end_ns"] / 1000 + offset
    slew = abs(guest_entry[1].get("skew_ppm", 0.0)) * 1e-6 * max(0, guest_entry[1]["read_end_us"] -
                                                                  (w_end_ns / 1000 + offset))
    return {"w0_us": w0, "w1_us": w1, "margin_us": th["width_us"] + EDGE_MARGIN_US + slew, "slew_us": slew}, None


def step_rates(out, classes, window, dirty_records):
    """R and P (with the evicted and ambiguous variants) and g45's outside share."""
    k = out["k_held"]
    w_s, r_s, a_s = window["w_s"], window["r_s"], window["a_s"]
    out["R_s"], out["P_s"] = projected(k, w_s, r_s, a_s)
    out["R_with_evicted_s"], out["P_with_evicted_s"] = projected(k + len(classes["evicted"]), w_s, r_s, a_s)
    out["R_with_ambiguous_s"], out["P_with_ambiguous_s"] = projected(k + len(classes["ambiguous"]), w_s, r_s, a_s)
    inside = []
    for record in dirty_records:
        phases = {row["phase"]: row["at_us"] for row in record.get("phases", [])}
        drain = phases.get("INSTALL_DRAIN", 0) - phases.get("DRAIN", phases.get("INSTALL_DRAIN", 0))
        if record.get("end_us"):
            inside.append((record["end_us"] - max(0, drain)) / 1e6)
    if inside and out["R_s"]:
        out["g45_outside_share"] = max(0.0, out["R_s"] - median(inside)) / out["R_s"]


def step_inputs(manifest, reads, guests, log, th):
    """Section 5's inputs: W, k_held, classes, completeness, R, P, the alarm bound."""
    step = manifest["step"]
    labels = [summary["label"] for summary, _, _ in reads]
    before = reads[labels.index(step["before"])][0]
    after_summary, after_records, after_held = reads[labels.index(step["after"])]
    window = step_window(log)
    out = {"alarm": window["alarm"], "w_s": window["w_s"], "r_s": window["r_s"], "a_s": window["a_s"],
           "total_before": before["total"], "total_after": after_summary["total"], "w_mapping": None,
           "k_held": 0, "complete_rounds": 0, "classes": None, "listed": [], "complete": None,
           "R_s": None, "P_s": None, "P_with_evicted_s": None, "P_with_ambiguous_s": None,
           "R_with_evicted_s": None, "R_with_ambiguous_s": None, "P_lower_bound_s": None,
           "inconsistent": False, "insufficient": False, "saves": None, "g45_outside_share": None}
    mapping, why = map_w(step, guests, window, th)
    if mapping is None:
        out.update(w_mapping="unknown", inconsistent=True, why=why)
        return out
    out["w_mapping"] = mapping
    classes, listed, outside = classify_step(after_records, before["total"], after_summary["total"],
                                             mapping["w0_us"], mapping["w1_us"], mapping["margin_us"])
    out.update(classes=classes, listed=listed, outside=outside)
    out["complete"] = completeness(classes, before["total"], after_summary["total"], outside)
    if not out["complete"]:
        out.update(inconsistent=True, why="completeness: total delta differs from the classified seqs")
        return out
    out["k_held"] = len(classes["dirty"])
    out["complete_rounds"] = sum(1 for seq in classes["dirty"] if seq in after_held)
    dirty_records = [after_records[seq] for seq in classes["dirty"]]
    out["saves"] = [{"us": row.get("save_us", 0), "bytes": row.get("save_bytes", 0)}
                    for seq in classes["dirty"] if seq in after_held
                    for row in after_held[seq].get("acks", []) + after_held[seq].get("phases", [])
                    if row.get("save_us")]
    if window["alarm"]:
        held = [record["end_us"] for record in dirty_records if record.get("end_us")]
        out["P_lower_bound_s"] = (T5_MIN_ROUNDS * min(held) / 1e6 + T5_READS * window["r_s"] + window["a_s"]) \
            if held else None
        out["elapsed_s"] = (window["last_stamp_ns"] - window["w_start_ns"]) / 1e9
        return out
    if out["k_held"] < MIN_DIRTY_ROUNDS:
        out.update(insufficient=True, why="k_held below 2: R is not computed")
        return out
    step_rates(out, classes, window, dirty_records)
    return out


def route_blockers(verdicts):
    """(guest, confirmed, unknown): the candidates that bar a deadline or option D.

    guest: confirmed 7 or 9 (investigate the guest first). confirmed: every
    other confirmed candidate but 12 and 13 (unknown by construction), each
    with its own fix task (11: BLOCKED resends). unknown: 5, 6, 7 or 9 left
    unknown (h45 review 1's safe default, like the without-f45 rule: an
    unresolved exporter or guest stage never gets a deadline).
    """
    guest = [name for name in GUEST_CANDIDATES if verdicts.get(name) == "confirmed"]
    confirmed = [name for name, value in sorted(verdicts.items())
                 if value == "confirmed" and name not in UNROUTED and name not in GUEST_CANDIDATES]
    unknown = [name for name in UNKNOWN_BARS if verdicts.get(name, "unknown") == "unknown"]
    return guest, confirmed, unknown


def choose_route(sufficiency, step, verdicts, table, g_share, f45, g45, c_split):
    """Section 5's table; the earlier row wins. Returns the route and the numbers."""
    base = {"P_s": None if not step else step["P_s"], "G": g_share}
    if step is None or step["inconsistent"] or step["alarm"] or step["insufficient"] or \
            not sufficiency["sufficient"]:
        why = ("no step" if step is None else "step alarm" if step["alarm"] else
               "inconsistent step data" if step["inconsistent"] else "insufficient data")
        return {**base, "route": "none", "next": "repeat the diagnostic (never a T5 run)", "why": why}
    cd = table.get("C+D", {}).get("median_s")
    if not f45 and cd is not None and cd >= CONFIRM_SECONDS:
        return {**base, "route": "none", "next": "guest or exporter, unresolved: fix f45's part and run one more "
                "diagnostic window; never a deadline", "why": "without f45, C+D median >= 0.25 s"}
    guest, confirmed, unknown = route_blockers(verdicts)
    if (g_share is not None and g_share >= CONFIRM_SHARE) or guest:
        return {**base, "route": "investigate the guest first", "next": "candidate 7 or 9 (or C+D); no deadline",
                "why": "G >= 25 %" if not guest else "candidate " + " and ".join(guest) + " confirmed"}
    g45_fix = not g45 and step.get("g45_outside_share") is not None and step["g45_outside_share"] >= CONFIRM_SHARE
    removed = sum(table.get(stage, {}).get("median_s") or 0 for stage in fixed_stages(confirmed))
    rounds = max(T5_MIN_ROUNDS, T5_PAGES_PER_ROUND * step["k_held"])
    p_fixed = step["P_s"] - rounds * ACK_PHASES_PER_ROUND * removed
    base.update(P_fixed_s=p_fixed, fixable=confirmed + (["g45"] if g45_fix else []))
    if p_fixed <= FIX_LIMIT:
        return {**base, "route": "fix", "next": "file the fix tasks, new candidate, same diagnostic again",
                "why": "P with the confirmed fixes removed <= 230 s"}
    if g45_fix:
        return {**base, "route": "fix first", "next": "measure g45 before any deadline or option D",
                "why": "g45 is a confirmed fixable candidate"}
    if confirmed:
        return {**base, "route": "fix first", "next": "each confirmed candidate's fix task (" +
                ", ".join(confirmed) + ("; 11: BLOCKED resends" if "11" in confirmed else "") +
                "); no deadline or option D", "why": "a candidate is confirmed"}
    if unknown:
        return {**base, "route": "none", "next": "exporter or guest unresolved (candidates " + ", ".join(unknown) +
                " unknown): fix the missing f45 part and run one more diagnostic window; never a deadline",
                "why": "candidate 5, 6, 7 or 9 unknown"}
    if step["P_s"] * ROUTE_MARGIN <= DEADLINE_SPARE:
        return {**base, "route": "reviewed T5-only deadline", "next": "T5-945-1 and the T7early gate check",
                "why": "P x 1.25 <= 926 s, no candidate confirmed"}
    if step["P_s"] * ROUTE_MARGIN <= OPTION_D_SLOT:
        return {**base, "route": "option D", "next": "T5-only deadline in its own fill", "why": "P x 1.25 <= 1850 s"}
    return {**base, "route": "fix first", "next": "mandatory; no T5 run", "why": "P x 1.25 > 1850 s"}


def fixed_stages(fixable):
    """Stages whose median a confirmed fix removes per phase."""
    stages = {"1": ["prepare"], "2": ["transfer", "entry", "save", "check", "rest"], "3": ["A"], "4": ["B"]}
    return sorted({stage for name in fixable for stage in stages.get(name, [])})


def table_text(record):
    """The text table the d45 record prints (reads, classes, stages, route)."""
    lines = ["d45 recall timing join (%s): diagnostic, not a zq3 run, not T5" % record["version"],
             "read  reply_bytes  total  records_seq  timings_bytes  entries  omitted  oldest_seq  K_eff  check"]
    for read in record["reads"]:
        lines.append("%s  %d  %d  %s  %d  %d  %s  %s  %d  %s" % (
            read["label"], read["reply_bytes"], read["total"], read["records_seq"], read["timings_bytes"],
            read["entries"], read["omitted"], read["oldest_seq"], read["k_eff"], read["self_check"]))
    lines.append("classes: " + json.dumps(record["class_counts"], sort_keys=True))
    for name, value in record["stages"].items():
        lines.append("stage %-8s median_s=%s p90_s=%s share=%s n=%d" % (
            name, value["median_s"], value["p90_s"], value["share"], value["n"]))
    lines.append("candidates: " + json.dumps(record["candidates"], sort_keys=True))
    lines.append("route: " + json.dumps(record["route"], sort_keys=True))
    return "\n".join(lines) + "\n"


def write_exclusive(path, raw):
    fd = os.open(path, os.O_CREAT | os.O_EXCL | os.O_WRONLY | os.O_NOFOLLOW, 0o600)
    with os.fdopen(fd, "wb") as stream:
        stream.write(raw)
        stream.flush()
        os.fsync(stream.fileno())


def main(argv=None):
    parser = argparse.ArgumentParser(description=__doc__, formatter_class=argparse.RawDescriptionHelpFormatter)
    parser.add_argument("--inputs", required=True)
    parser.add_argument("--inputs-sha256", required=True)
    parser.add_argument("--record", required=True, help="new exclusive 0600 JSON record")
    parser.add_argument("--table", required=True, help="new exclusive 0600 text table")
    args = parser.parse_args(argv)
    manifest = json.loads(pinned({"path": args.inputs, "sha256": args.inputs_sha256}, "inputs"),
                          object_pairs_hook=unique)
    record = build(manifest)
    raw = (json.dumps(record, sort_keys=True, separators=(",", ":"), allow_nan=False) + "\n").encode()
    write_exclusive(args.record, raw)
    write_exclusive(args.table, table_text(record).encode())
    print(json.dumps({"record": args.record, "record_sha256": hashlib.sha256(raw).hexdigest(),
                      "version": VERSION, "diagnostic": True, "acceptance": False,
                      "route": record["route"]["route"]}, sort_keys=True))
    return 0


if __name__ == "__main__":
    try:
        sys.exit(main())
    except (OSError, ValueError, KeyError, TypeError, Refused) as failure:
        print("refuse: " + type(failure).__name__ + ": " + str(failure), file=sys.stderr)
        sys.exit(1)
