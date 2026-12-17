#!/usr/bin/env python3
"""Offline host correlator for the zq3 retained-9p run (gaps G7, G10, G11).

Runs on the workstation and never contacts f3, Rocky or a runtime. Inputs are
the controller's own run directory (plan, state, guest logs) and raw replies
root copied off f3, each named with its SHA256: lifecycle client output of
`hfs-controlled-runtime --control SOCK --operation observe|arm-lost-reply` and
host path snapshots from host_snapshot.py. Outputs are new exclusive 0600
records; every record says acceptance:false.

  case        homelabfs-retained9p-host-correlation/1, the record controller.py
              `release` binds (T1-T5): an OBSERVE before and one after the case,
              same runtime/cut/epoch, plan boot/provider/sessions, unchanged
              domain phases, domain fences unchanged or risen by exactly the
              recalls completed on them in between (R27-1), unchanged
              journal/ledger/transport identities and an advanced applied position.
  lost-reply  homelabfs-retained9p-lost-reply-correlation/1 (T9): ARM binding
              and intent filter, the fired UNCERTAIN exposure and its dropped
              opcode, source effect since arming and the guest CALL/re-read
              observations.
  k04         homelabfs-retained9p-k04-after-loss/1 (T11): guest I/O on m1
              after host loss failed and the host path (baseline, before,
              after snapshots) showed no raw-directory effect. A blocked
              session refuses locally with EACCES or EHOSTDOWN, the same
              errnos a host refusal maps to, so the errno never decides
              (w25): the probe counts only with the guest's dmesg block
              capture (--guest-blocks) showing no m1 block line and no m1
              blocked errno in the T9 re-read or T10 quiesce; either makes it
              vacuous, and no capture leaves it unproven. A FENCED T10 blocks
              m1 through its always-pending VIEW_WAIT about 1 s after the
              RESTART (zq3-r36), so that data probe is vacuous by design.
              Since task 035 K04 can instead rest on that exchange itself
              (`k04_basis` "host-exchange"): exactly one m1 "blocked by
              uncertain control result on OP (-112), exporter ERROR 5" line,
              every m1 line on ERROR 5 and no earlier m1 block. ERROR 5
              (UNAVAILABLE, hfs9p.c _error_reason(EHOSTDOWN)) comes from the
              exporter's endpoint check, from _native_begin inside a native
              read or write, or from the runtime's Unavailable on a native
              read: it shows the host side answered an m1 exchange
              UNAVAILABLE after the loss, not that no byte moved. The
              raw-directory checks are the no-effect evidence and still
              have to hold. This basis is weaker than K04's goal: it
              observes a refused VIEW_WAIT, not a refused guest write
              reaching the host ("K04 (host-exchange, weaker)").
  command     the exact lifecycle client argv for observe, arm-lost-reply
              (optionally --lost-intent MKDIR, d44) or restart from the
              latest OBSERVE; restart only after the quiesce
              step and an OBSERVE showing the C9 cut precondition. It prints
              argv and executes nothing.

A plan's declared deferrals (controller.py `deferred`, z64; T5
mapped-pressure per q64) are repeated as `deferred` in the lost-reply and k04
records and the command output: "after the released batch" then means every
PLANNED case released, and nothing here lets a deferred case look run. A
resuming plan (controller.py `resumed`, z15) counts its resumed cases as
released by the earlier runs the controller state names; the records carry
`resumed` (case and run) only for such a plan.

The d45 diagnostic (h45, controller.py `diagnose`) is never correlatable:
`case` refuses any name outside CASES and any log whose terminal says
`action: "diagnostic"`, and `lost-reply` and `k04` refuse a run whose plan
opted into a diagnostic or whose state holds one. Its data goes only to the
offline recall_timing_join.py, whose record this tool never reads.

A binding problem (wrong run, digest, runtime, stale cut, wrong case) refuses
and writes nothing. For T9/T11 the observed outcome, good or bad, is the
record's content; it never becomes acceptance.
"""
import argparse
import datetime
import errno
import importlib.util
import json
import os
from pathlib import Path
import re
import sys


def load_controller():
    """The controller from the same directory, loaded by path (works under -I)."""
    path = Path(__file__).with_name("controller.py")
    spec = importlib.util.spec_from_file_location("retained9p_controller", path)
    module = importlib.util.module_from_spec(spec)
    spec.loader.exec_module(module)
    return module


controller = load_controller()
Refused = controller.Refused
EVIDENCE_VERSION = "homelabfs-controlled-evidence/2"  # /2: provider ledgers carry Claims (b84)
# Optional additive /2 fields (nc4 transport.failure, ce4 controller.recalls,
# the view controller recall history, with its optional 2h4 "blocked" reasons
# and vj4 "self_admissions" count) are diagnostics this correlator ignores,
# except that a case's two OBSERVEs must carry the recall history, which must
# explain every admitted domain fence change (check_domains, zq3-r27 R27-1).
OBSERVE_FORMAT = "homelabfs-retained9p-host-observe/1"
LOST_REPLY_VERSION = "homelabfs-retained9p-lost-reply-correlation/1"
K04_VERSION = "homelabfs-retained9p-k04-after-loss/1"
SNAPSHOT_VERSION = "homelabfs-retained9p-host-path-snapshot/1"  # Same as host_snapshot.py.
STAGING_PREFIX = "/var/tmp/hfs-validation-xz3/"  # Same as host_snapshot.PREFIX.
SNAPSHOT_ORDER = ["baseline", "before", "after"]
# T11 probes the unarmed m1: T9 leaves m0's guest session blocked, so m0's
# refusals would be local (EACCES or EHOSTDOWN) and say nothing about the host.
# m1 can block too: in zq3-r36 its VIEW_WAIT failed about 1 s after the FENCED
# RESTART (exporter ERROR 5), 9 s before the after-loss probe (w25).
K04_DOMAIN = 1
# Intent filters a runtime with the d44 fixture accepts (lost_reply.go
# LostReplyIntentMkdir). A guest mkdir(2) always sends GETATTR and LOOKUP CALLs
# before MKDIR, so only the MKDIR filter can drop the mutating reply itself.
# An older runtime has no filter: its ARM exposure carries no "intent".
LOST_REPLY_INTENTS = ["MKDIR"]
# The lifecycle client prints the raw reply (at most 128 KiB) plus a newline.
REPLY_LIMIT = (128 << 10) + 1
SNAPSHOT_LIMIT = 64 << 10
RECORD_LIMIT = 512 << 10  # controller.py reads a correlation with this bound.
POSITION = ["Volume", "Generation", "Configuration", "Epoch", "Sequence"]
SERVICE_IDENTITY = ["journal", "owner", "generation", "configuration"]
RETAINED = "payload-retained-awaiting-correlation"
CASE_LIMITS = [
    "OBSERVE is the daemon's own inert evidence; this record correlates identities, not durability",
    "an advanced applied position shows a committed journal effect, not which guest syscall made it",
    "PTE/TLB exclusion, funded drains and recovery after owner loss are not covered",
]


def retained_run(output, plan_sha256):
    """The controller's run directory, read only: exact plan digest, no error."""
    controller.check_output_path(output)
    output = Path(output)
    raw = controller.read(output / "plan.json")
    if controller.digest(raw) != plan_sha256:
        raise Refused("exact batch plan digest differs")
    plan = controller.parse(raw)
    controller.validate_shape(plan)
    state = controller.load(output / "state.json")
    if state.get("plan_sha256") != plan_sha256 or "error" in state:
        raise Refused("run state differs or recorded an error; inspect, never correlate")
    return output, plan, state


def load_reply(path, sha256):
    """One raw lifecycle reply pinned by its digest; duplicate keys refuse."""
    if not isinstance(sha256, str) or not controller.HASH.fullmatch(sha256):
        raise Refused("exact reply digest required")
    reply = controller.parse(controller.verified_bytes(path, sha256, REPLY_LIMIT))
    if not isinstance(reply, dict) or type(reply.get("sequence")) is not int or reply["sequence"] <= 0:
        raise Refused("lifecycle reply without a positive sequence")
    return {"sha256": sha256, "sequence": reply["sequence"], "reply": reply}


def evidence_of(entry, label):
    """A complete SERVING OBSERVE without publication or a RESTART attempt."""
    reply = entry["reply"]
    evidence = reply.get("evidence")
    if reply.get("status") != "OBSERVED" or not isinstance(evidence, dict):
        raise Refused(label + " is not an OBSERVED reply")
    if evidence.get("version") != EVIDENCE_VERSION or evidence.get("publication", "missing") is not None:
        raise Refused(label + " evidence version/publication differs")
    if evidence.get("complete") is not True or evidence.get("stage") != "SERVING":
        raise Refused(label + " OBSERVE is incomplete or not SERVING")
    if "restart" in evidence:
        raise Refused(label + " OBSERVE follows a RESTART attempt")
    return evidence


def check_same_binding(first, second, labels):
    """Strictly later sequence, same runtime and the same cut/epoch."""
    if second["sequence"] <= first["sequence"]:
        raise Refused("lifecycle sequence must increase: " + " -> ".join(labels))
    a, b = first["reply"]["evidence"], second["reply"]["evidence"]
    if a.get("runtime") != b.get("runtime"):
        raise Refused("runtime differs between " + " and ".join(labels))
    if (a.get("cut"), a.get("epoch")) != (b.get("cut"), b.get("epoch")):
        raise Refused("stale or rotated cut/epoch between " + " and ".join(labels))


def resumed_of(plan):
    """z15: which earlier run released each resumed case; {} for any other plan."""
    record = controller.deferral_record(plan)
    return {"resumed": record["resumed"]} if "resumed" in record else {}


def plan_identity(plan):
    # z15: a plan whose every planned case is resumed carries it in `session`.
    request = controller.session_identity(plan)
    return {"boot_id": request["boot_id"], "provider_nonce": request["provider_nonce"],
            "sessions": [mount["session"] for mount in request["mounts"]]}


def admission_of(evidence, plan, label):
    """Exactly the plan's guest: one unfenced admission, boot, provider, sessions."""
    identity = plan_identity(plan)
    admissions = evidence.get("admissions")
    if not isinstance(admissions, list) or len(admissions) != 1 or not isinstance(admissions[0], dict):
        raise Refused(label + " must carry exactly one guest admission")
    admission = admissions[0]
    if admission.get("fenced") is not False or admission.get("refresh_error"):
        raise Refused(label + " admission fenced or refresh failed")
    if (admission.get("boot_id"), admission.get("provider_nonce")) != (
            identity["boot_id"], identity["provider_nonce"]):
        raise Refused(label + " guest boot/provider differs from the plan")
    domains = admission.get("domains")
    if (not isinstance(domains, list) or not all(isinstance(row, dict) for row in domains) or
            sorted(str(row.get("session")) for row in domains) != sorted(identity["sessions"])):
        raise Refused(label + " admitted domains differ from the plan sessions")
    return {"boot_id": admission["boot_id"], "provider_nonce": admission["provider_nonce"],
            "domains": sorted([row.get("session"), row.get("phase"), row.get("fence")]
                              for row in domains)}


def position(value, label):
    """(identity, order) of a journal position; Volume/Generation/Configuration fixed."""
    if (not isinstance(value, dict) or set(value) != set(POSITION) or
            type(value["Epoch"]) is not int or type(value["Sequence"]) is not int):
        raise Refused(label + " applied position missing or malformed")
    return [value["Volume"], value["Generation"], value["Configuration"]], (value["Epoch"], value["Sequence"])


def service_of(evidence, label):
    service = evidence.get("service")
    if not isinstance(service, dict) or service.get("error") or service.get("state") != "SERVING":
        raise Refused(label + " service source missing, failed or not SERVING")
    if not all(isinstance(service.get(key), str) and service[key] for key in SERVICE_IDENTITY):
        raise Refused(label + " journal/owner/generation/configuration identity missing")
    position(service.get("applied"), label)
    return service


def advanced(before, after, label):
    """True when the applied position moved forward; identity changes refuse."""
    identity, order = position(before.get("applied"), label)
    later_identity, later_order = position(after.get("applied"), label)
    if identity != later_identity:
        raise Refused(label + " applied position identity changed")
    if later_order < order:
        raise Refused(label + " applied position went backwards")
    return later_order > order


def check_service_identity(before, after, label):
    if [before[key] for key in SERVICE_IDENTITY] != [after[key] for key in SERVICE_IDENTITY]:
        raise Refused(label + " journal/owner/generation/configuration changed")


def ledger_identity(ledger, keys, label):
    if not isinstance(ledger, dict) or not all(key in ledger for key in keys):
        raise Refused(label + " ledger evidence missing")
    return [ledger[key] for key in keys]


def owners_of(evidence, plan, label):
    """Provider/view-controller ledger identities and the transport binding."""
    providers = evidence.get("providers")
    if (not isinstance(providers, list) or not all(isinstance(row, dict) for row in providers) or
            sorted(str(row.get("session")) for row in providers) != sorted(plan_identity(plan)["sessions"])):
        raise Refused(label + " providers differ from the plan sessions")
    if any(row.get("error") for row in providers):
        raise Refused(label + " provider evidence failed")
    view = evidence.get("controller") or {}
    transport = evidence.get("transport") or {}
    if view.get("error") or transport.get("error") or type(transport.get("high")) is not int:
        raise Refused(label + " view controller or transport evidence failed")
    return {"providers": sorted([row["session"]] + ledger_identity(
                row.get("ledger"), ["Ledger", "Device", "Inode"], label) for row in providers),
            "controller": ledger_identity(view.get("ledger"), ["Device", "Inode"], label),
            "transport": [transport.get("controller"), transport.get("fuse_session")],
            "high": transport["high"]}


def check_owners(first, second, plan, labels):
    a, b = owners_of(first, plan, labels[0]), owners_of(second, plan, labels[1])
    for key, name in [("providers", "provider ledger"), ("controller", "view controller ledger"),
                      ("transport", "transport controller/FUSE session")]:
        if a[key] != b[key]:
            raise Refused(name + " identity changed between " + " and ".join(labels))
    if b["high"] < a["high"]:
        raise Refused("transport high-water went backwards")
    return b


def recall_history(evidence, label):
    """The view controller's ce4 recall history, required in every case OBSERVE.

    ce4 is in every daemon since r18 (086d7cde), and controller.py admits only
    the r27 rebuild, so a case OBSERVE without it is not legitimate evidence.
    """
    history = (evidence.get("controller") or {}).get("recalls")
    if (not isinstance(history, dict) or type(history.get("total")) is not int or
            not isinstance(history.get("recalls"), list) or
            not all(isinstance(row, dict) and isinstance(row.get("id"), str) and
                    isinstance(row.get("participants"), list) and
                    all(isinstance(session, str) for session in row["participants"])
                    for row in history["recalls"])):
        raise Refused(label + " recall history missing or malformed; domain fences "
                      "cannot be checked")
    return history


def new_recalls(first, second, labels):
    """The records of the recalls started between two OBSERVEs, oldest first.

    The ring appends in start order and Total counts every start, so the
    recalls started in between are the later history's last (Total
    difference) records. They count only when anchored: the record just
    before them must be the earlier history's newest record, or, when the
    earlier OBSERVE had seen no recall at all, nothing may precede them. A
    record left out by Omitted or ring eviction, on either side (a fully
    omitted earlier history included), breaks the anchor and refuses.
    """
    started = second["total"] - first["total"]
    rows = second["recalls"]
    if started < 0 or len(rows) < started:
        raise Refused("recall history does not hold every recall between " + " and ".join(labels))
    new, before = rows[len(rows) - started:], rows[:len(rows) - started]
    if first["total"] == 0:
        anchored = not before
    else:
        anchored = bool(first["recalls"]) and bool(before) and before[-1]["id"] == first["recalls"][-1]["id"]
    if not anchored or {row["id"] for row in new} & {row["id"] for row in first["recalls"]}:
        raise Refused("recall history does not hold every recall between " + " and ".join(labels))
    return new


def completed_recalls(one, two, sessions, labels):
    """Per session, the recalls that completed between two OBSERVEs.

    A completed recall advances the fence of exactly the domains that received
    its events (viewcontrol advanceFences: its participants) by one. The
    history is diagnostic memory of the same controller (same runtime, so a
    restart, which empties it, is already refused); new_recalls picks the
    recalls started in between. A recall still OPEN at the first OBSERVE, or
    one in between that did not complete or fenced a participant, leaves the
    fences unexplained, so it refuses.
    """
    first, second = recall_history(one, labels[0]), recall_history(two, labels[1])
    if any(row.get("outcome") == "OPEN" for row in first["recalls"]):
        raise Refused("recall in flight at " + labels[0] + "; domain fences cannot be checked")
    new = new_recalls(first, second, labels)
    counts = {session: 0 for session in sessions}
    for row in new:
        if row.get("outcome") != "COMPLETED" or row.get("fenced"):
            raise Refused("recall " + row["id"] + " between " + " and ".join(labels) +
                          " did not complete unfenced")
        for session in row["participants"]:
            counts[session] = counts.get(session, 0) + 1
    return counts


def check_domains(admission, later, one, two, labels):
    """Same sessions and phases; each fence changes by exactly its completed recalls.

    Always checked against the recall history, also when nothing moved
    (review of 2q4: an unchanged admission after completed recalls on a
    domain is a stale admission observation). zq3-r27 R27-1: in-case RELEASE
    and EXPECTED_TARGET recalls on m0 raised its fence 1 -> 5 by design. Every
    domain must keep its phase, a moved fence needs REOPENED at both ends (the
    phase a completed recall leaves), and each fence must have changed by
    exactly the number of completed recalls that had the domain as a
    participant between the two OBSERVEs: a fence that fell, rose further or
    rose without a recall, and a recall that left no fence rise, refuse; no
    new recall and no change accepts. Only the change is compared, never the
    absolute fence value (r27: fence 1 after one bootstrap recall), and the
    revision is still not compared (r27: 4 -> 40 for four recalls, not a
    per-recall step). Returns the per-session counts (0 for each plan session
    without a recall).
    """
    sessions = [row[0] for row in admission["domains"]]
    counts = completed_recalls(one, two, sessions, labels)
    for (session, phase, fence), (_, later_phase, later_fence) in zip(admission["domains"], later["domains"]):
        if phase != later_phase:
            raise Refused("admitted domain phase of " + str(session) + " changed between " + " and ".join(labels))
        if type(fence) is not int or type(later_fence) is not int:
            raise Refused("admitted domain fence of " + str(session) + " malformed")
        if later_fence < fence:
            raise Refused("admitted domain fence of " + str(session) + " went backwards")
        if later_fence != fence and phase != "REOPENED":
            raise Refused("admitted domain fence of " + str(session) + " changed outside REOPENED")
        if later_fence - fence != counts.get(session, 0):
            raise Refused("admitted domain fence of " + str(session) + " changed by " +
                          str(later_fence - fence) + ", not by the " + str(counts.get(session, 0)) +
                          " recalls completed on it between " + " and ".join(labels))
    return counts


def check_pair(first, second, plan, labels):
    """Two OBSERVEs of one unchanged runtime incarnation; returns a summary."""
    one, two = evidence_of(first, labels[0]), evidence_of(second, labels[1])
    check_same_binding(first, second, labels)
    admission = admission_of(one, plan, labels[0])
    later = admission_of(two, plan, labels[1])  # Same plan boot/provider/sessions as the first.
    recalls = check_domains(admission, later, one, two, labels)
    before, after = service_of(one, labels[0]), service_of(two, labels[1])
    check_service_identity(before, after, labels[1])
    owners = check_owners(one, two, plan, labels)
    return {"runtime": two["runtime"], "cut": two["cut"], "epoch": two["epoch"],
            **{key: after[key] for key in SERVICE_IDENTITY},
            "applied_before": before["applied"], "applied_after": after["applied"],
            "advanced": advanced(before, after, labels[1]), "admission": admission,
            "admission_retained": later, "recalls_completed": recalls,
            "providers": owners["providers"], "controller_ledger": owners["controller"],
            "transport": owners["transport"], "transport_high": owners["high"]}


def entry_record(entry):
    return {"sha256": entry["sha256"], "sequence": entry["sequence"], "reply": entry["reply"]}


DIAGNOSTIC_REFUSAL = "diagnostic output is not correlatable"


def refuse_diagnostic_run(plan, state):
    """h45: a run whose plan opted into the d45 diagnostic, or whose state
    holds a diagnostic entry, is never T9-T11 (or any zq3) evidence."""
    if "diagnostic" in plan or "diagnostic" in state:
        raise Refused(DIAGNOSTIC_REFUSAL + ": a diagnostic run is never T9-T11 evidence")


def retained_case(output, state, case):
    """The case the controller holds retained, its verified log and admission."""
    if case not in controller.CASES:
        raise Refused(DIAGNOSTIC_REFUSAL + ": not a case: " + str(case))
    cases = state.get("cases", [])
    if not cases or cases[-1].get("name") != case or cases[-1].get("state") != RETAINED:
        raise Refused("case is not the retained case awaiting host correlation: " + str(case))
    record = cases[-1]
    raw = controller.read(output / case / "stdout.log", controller.STREAM_LIMIT)
    if controller.digest(raw) != record["stdout_sha256"]:
        raise Refused("retained case evidence changed")
    events = controller.read_events(raw)
    # h45: a diagnostic's log is never a case's, whatever else it holds.
    if (not events or events[-1].get("action") == "diagnostic" or
            any(event.get("event") == "diagnostic-observed" for event in events)):
        raise Refused(DIAGNOSTIC_REFUSAL)
    if controller.retained_event(events, case)["inventory_sha256"] != record["inventory_sha256"]:
        raise Refused("retained inventory differs from controller state")
    admitted = [event for event in events if event.get("event") == "admitted"]
    if len(admitted) != 1:
        raise Refused("retained case log must hold exactly one guest admission")
    return record, admitted[0]


def previous_retained(output, state):
    """The preceding case's bound retained OBSERVE, or None for the first case."""
    cases = state["cases"]
    if len(cases) < 2:
        return None, None
    previous = cases[-2]
    if previous.get("state") != "released" or not previous.get("correlation_sha256"):
        raise Refused("previous case was not released with a bound correlation")
    raw = controller.verified_bytes(output / previous["name"] / "correlation.json",
                                    previous["correlation_sha256"], RECORD_LIMIT)
    retained = controller.parse(raw)["host_observe"]["retained"]
    return previous["correlation_sha256"], retained


def check_chain(previous, baseline):
    """The baseline follows the previous case's release in the same incarnation."""
    if previous is None:
        return
    one, two = previous["reply"]["evidence"], baseline["reply"]["evidence"]
    if baseline["sequence"] <= previous["sequence"]:
        raise Refused("baseline OBSERVE predates the previous case's correlation")
    if (one.get("runtime"), one.get("cut"), one.get("epoch")) != (
            two.get("runtime"), two.get("cut"), two.get("epoch")):
        raise Refused("stale or rotated cut/epoch since the previous case")
    if not advanced(one["service"], two["service"], "baseline after previous release"):
        raise Refused("baseline shows no applied effect of the previous release")


def case_record(output, plan_sha256, case, baseline, retained):
    """homelabfs-retained9p-host-correlation/1 for the retained case (G7)."""
    output, plan, state = retained_run(output, plan_sha256)
    record, admitted = retained_case(output, state, case)
    summary = check_pair(baseline, retained, plan, ("baseline", "retained"))
    for entry in [baseline, retained]:
        if "lost_reply" in entry["reply"]["evidence"]:
            raise Refused("case OBSERVE shows an armed lost-reply fixture")
    if not summary["advanced"]:
        raise Refused("journal applied position did not advance across the case")
    guest = (admitted.get("boot_id"), admitted.get("provider_nonce"))
    if guest != (summary["admission"]["boot_id"], summary["admission"]["provider_nonce"]):
        raise Refused("guest admission differs from host admission")
    previous_sha256, previous = previous_retained(output, state)
    check_chain(previous, baseline)
    host = {"format": OBSERVE_FORMAT, "baseline": entry_record(baseline),
            "retained": entry_record(retained), "previous_correlation_sha256": previous_sha256,
            "summary": summary, "limits": CASE_LIMITS}
    return {"version": controller.CORRELATION_VERSION, "run_id": plan["run_id"], "case": case,
            "case_stdout_sha256": record["stdout_sha256"],
            "inventory_sha256": record["inventory_sha256"], "host_observe": host,
            "acceptance": False}


def completed_steps(output, state):
    """Completed lifecycle steps with their re-verified guest observations."""
    steps = {}
    for item in state.get("lifecycle", []):
        if item.get("state") != "completed":
            raise Refused("lifecycle step not completed: " + str(item.get("step")))
        path = output / ("lifecycle-" + item["step"]) / "stdout.log"
        checked = controller.check_step_terminal(path, item["step"])
        if checked["stdout_sha256"] != item.get("stdout_sha256"):
            raise Refused("lifecycle step evidence changed: " + item["step"])
        steps[item["step"]] = checked
    return steps


def require_steps(steps, names):
    missing = [name for name in names if name not in steps]
    if missing:
        raise Refused("required lifecycle step evidence missing: " + ",".join(missing))


def armed_view(armed, before, evidence, session):
    """The ARMED reply: current cut/epoch, m0's session, an unfired CALL fixture
    with no intent filter (any CALL) or the MKDIR filter."""
    reply = armed["reply"]
    view = reply.get("lost_reply")
    if reply.get("status") != "ARMED" or not isinstance(view, dict):
        raise Refused("ARM reply is not ARMED")
    if armed["sequence"] <= before["sequence"]:
        raise Refused("ARM sequence must follow the pre-arm OBSERVE")
    if (view.get("cut"), view.get("epoch")) != (evidence["cut"], evidence["epoch"]):
        raise Refused("ARM used a stale cut/epoch")
    exposure = view.get("exposure")
    if (view.get("session") != session or view.get("error") or not view.get("fixture") or
            not isinstance(exposure, dict) or exposure.get("state") != "ARMED" or
            exposure.get("operation") != "CALL" or exposure.get("session") != session or
            type(exposure.get("armed_high")) is not int or
            ("intent" in exposure and exposure["intent"] not in LOST_REPLY_INTENTS)):
        raise Refused("ARM reply is not an unfired CALL fixture on m0's session")
    baseline = view.get("baseline")
    if not isinstance(baseline, dict):
        raise Refused("ARM reply without its source baseline")
    check_service_identity(service_of(evidence, "pre-arm"), service_of({"service": baseline}, "arm baseline"),
                           "arm baseline")
    return view


def fired_exposure(evidence, view):
    """The armed fixture in the post-CALL OBSERVE; None while it never fired."""
    found = evidence.get("lost_reply")
    keys = ["fixture", "cut", "epoch", "session"]
    if not isinstance(found, dict) or [found.get(key) for key in keys] != [view[key] for key in keys]:
        raise Refused("post-CALL OBSERVE does not carry the armed fixture")
    exposure = found.get("exposure")
    if not isinstance(exposure, dict) or exposure.get("state") not in {"ARMED", "FIRED", "EXPIRED"}:
        raise Refused("post-CALL exposure record malformed")
    if exposure["state"] != "FIRED":
        return None
    hashes = [exposure.get(key) for key in ["command_hash", "response_hash", "dropped_hash"]]
    if (exposure.get("outcome") != "UNCERTAIN" or exposure.get("operation") != "CALL" or
            exposure.get("session") != view["session"] or type(exposure.get("cell")) is not int or
            exposure["cell"] <= view["exposure"]["armed_high"] or
            not isinstance(exposure.get("claim"), dict) or
            not all(isinstance(value, str) and controller.HASH.fullmatch(value) for value in hashes) or
            type(exposure.get("dropped_bytes")) is not int or exposure["dropped_bytes"] <= 0):
        raise Refused("fired exposure is not an UNCERTAIN CALL above the armed high-water")
    check_fired_intent(exposure, view["exposure"].get("intent"))
    return exposure


def check_fired_intent(exposure, intent):
    """A filtered fixture must have dropped exactly its armed intent opcode.

    Without a filter the dropped opcode is only informative (and absent on a
    runtime that predates d44), so any string or nothing is accepted.
    """
    dropped = exposure.get("dropped_opcode")
    if intent is not None and (exposure.get("intent") != intent or dropped != intent):
        raise Refused("fired exposure does not match the armed " + intent + " filter")
    if intent is None and (exposure.get("intent") is not None or
                           (dropped is not None and not isinstance(dropped, str))):
        raise Refused("fired exposure of an unfiltered fixture names a filter")


def reread_rows(reread):
    """Present re-read rows by domain index (0 armed, 1 unarmed)."""
    return {row.get("index"): row for row in reread.get("domains", [])
            if isinstance(row, dict) and row.get("present")}


def leaf_absent(row):
    return (row is not None and row.get("lstat_errno") == errno.ENOENT and
            row.get("listing_errno") == 0 and row.get("listing_matches") == 0)


def leaf_visible(row):
    return (row is not None and row.get("lstat_errno") == 0 and row.get("type") == "dir" and
            row.get("listing_matches") == 1)


# What the patched guest returns after a dropped CALL reply (R36-2, patch
# 0003). The lib9p exporter answers the dropped read with an ERROR that is not
# UNAVAILABLE (zq3-r36: "exporter ERROR 1"), hfs_transport turns it into
# -EPROTO and hfs_control's fault path blocks the session ("uncertain control
# result"). hfs_session_block's contract then refuses every later capture
# (lstat, listdir, open from userspace) with EACCES and every ordinary request
# or poll with EHOSTDOWN; its block line says "EACCES or EHOSTDOWN".
LOST_REPLY_CALL_ERRNO = errno.EPROTO
BLOCKED_ERRNOS = frozenset({errno.EACCES, errno.EHOSTDOWN})


def effect_seen(reread):
    """Leaf state from the domains that can still answer.

    The unarmed m1 decides: the guest blocks the armed m0's session after a
    dropped reply, so m0's EACCES or EHOSTDOWN says nothing about the leaf. m0
    counts only when it answered itself (not blocked) and m1 is unmounted.
    """
    rows = reread_rows(reread)
    armed, unarmed = rows.get(0), rows.get(1)
    blocked = armed is not None and armed.get("lstat_errno") in BLOCKED_ERRNOS
    decider = unarmed if unarmed is not None else (None if blocked else armed)
    return {"armed_domain_blocked": blocked,
            "armed_domain_errno": None if armed is None else armed.get("lstat_errno"),
            "decided_by_domain": None if decider is None else decider.get("index"),
            "visible": leaf_visible(decider), "absent": leaf_absent(decider)}


def errno_findings(exposure, call, reread):
    """Every guest errno outside the expected set, as a finding (fail closed).

    Fired: the CALL's mkdir fails with LOST_REPLY_CALL_ERRNO and m0's re-read
    with BLOCKED_ERRNOS. Not fired: the mkdir succeeds and m0 answers itself.
    The unarmed m1 always answers itself (lstat 0 or ENOENT, listing 0). The
    classification does not read these; the record carries them for review.
    """
    fired = exposure is not None
    findings = []

    def expect(name, value, allowed):
        if value not in allowed:
            findings.append("%s %r not in %s" % (name, value, sorted(allowed)))

    expect("lost-reply-call mkdir_errno", call.get("mkdir_errno"),
           {LOST_REPLY_CALL_ERRNO} if fired else {0})
    rows = reread_rows(reread)
    for index, row in sorted(rows.items(), key=lambda item: str(item[0])):
        armed = index == 0 and fired
        prefix = "lost-reply-reread m%s " % index
        expect(prefix + "lstat_errno", row.get("lstat_errno"),
               BLOCKED_ERRNOS if armed else {0, errno.ENOENT})
        expect(prefix + "listing_errno", row.get("listing_errno"), BLOCKED_ERRNOS if armed else {0})
    return findings


def classify(exposure, committed, call, seen):
    """Name what was observed; never a pass value."""
    if exposure is None:
        return "fixture-not-fired"
    if seen["decided_by_domain"] is None:
        return "effect-undetermined"
    if committed and seen["visible"]:
        return "dropped-reply-effect-committed-and-visible"
    if not committed and seen["absent"] and call.get("mkdir_errno") != 0:
        return "dropped-before-mutation"
    return "inconsistent"


LOST_REPLY_LIMITS = [
    "a guest mkdir(2) always issues GETATTR and LOOKUP CALLs before MKDIR (no guest warm-up "
    "avoids them); only an ARM with the MKDIR intent filter (armed_intent) targets the MKDIR "
    "reply, otherwise one of those or a background FORGET/PROCESS_EXIT CALL takes the drop",
    "dropped_opcode is the daemon's own record of the dropped CALL's intent opcode; a runtime "
    "without the d44 filter omits it and only the committed source shows a MKDIR effect",
    "the guest fails the CALL with EPROTO and blocks the armed m0 session after a dropped reply; "
    "m0's later syscalls fail with EACCES (capture refused) or EHOSTDOWN; the unarmed m1 "
    "re-read decides the leaf state, m0's error is recorded as armed_domain_blocked, and any "
    "errno outside these sets is listed in errno_findings",
    "the fixture record lives in daemon memory only; a crash loses it",
]


def lost_reply_record(output, plan_sha256, before, armed, after):
    """homelabfs-retained9p-lost-reply-correlation/1 for T9 (G10)."""
    output, plan, state = retained_run(output, plan_sha256)
    refuse_diagnostic_run(plan, state)
    steps = completed_steps(output, state)
    require_steps(steps, ["lost-reply-call", "lost-reply-reread"])
    session = plan_identity(plan)["sessions"][0]
    pre = evidence_of(before, "pre-arm")
    if "lost_reply" in pre:
        raise Refused("a fixture was already armed before this ARM")
    view = armed_view(armed, before, pre, session)
    post = evidence_of(after, "post-CALL")
    check_same_binding(before, after, ("pre-arm", "post-CALL"))
    if after["sequence"] <= armed["sequence"]:
        raise Refused("post-CALL OBSERVE must follow the ARM")
    service = service_of(post, "post-CALL")
    check_service_identity(view["baseline"], service, "post-CALL")
    committed = advanced(view["baseline"], service, "post-CALL")
    exposure = fired_exposure(post, view)
    call, reread = steps["lost-reply-call"], steps["lost-reply-reread"]
    seen = effect_seen(reread["observation"])
    return {"version": LOST_REPLY_VERSION, "run_id": plan["run_id"], "acceptance": False,
            "deferred": plan.get("deferred", []), **resumed_of(plan),
            "classification": classify(exposure, committed, call["observation"], seen),
            "fixture": view["fixture"], "session": session, "exposure": exposure,
            "armed_intent": view["exposure"].get("intent"),
            "dropped_opcode": None if exposure is None else exposure.get("dropped_opcode"),
            "committed_since_arm": committed, "effect_seen": seen,
            "errno_findings": errno_findings(exposure, call["observation"], reread["observation"]),
            "guest": {"call": call, "reread": reread},
            "replies": {"pre_arm": entry_record(before), "armed": entry_record(armed),
                        "post_call": entry_record(after)},
            "limits": LOST_REPLY_LIMITS}


def load_snapshot(path, sha256, run_id, label):
    """One host_snapshot.py output pinned by digest, for this run and label."""
    if not isinstance(sha256, str) or not controller.HASH.fullmatch(sha256):
        raise Refused("exact snapshot digest required")
    value = controller.parse(controller.verified_bytes(path, sha256, SNAPSHOT_LIMIT))
    controller.closed(value, ["version", "run_id", "label", "path", "taken_utc", "parent",
                              "target", "mountpoint", "listing"])
    if value["version"] != SNAPSHOT_VERSION or value["run_id"] != run_id or value["label"] != label:
        raise Refused("host snapshot version/run/label differs: " + label)
    listing = value["listing"]
    controller.closed(listing, ["errno", "names", "truncated"])
    if listing["errno"] is None and (not isinstance(listing["names"], list) or listing["truncated"]):
        raise Refused("host snapshot listing incomplete: " + label)
    return {"sha256": sha256, "snapshot": value}


def check_snapshot_set(snapshots, run_id):
    """baseline, before, after: one run-owned path, taken in that order on f3.

    The times all come from f3's clock, so only their order is compared;
    nothing is compared with the workstation's controller times.
    """
    if sorted(snapshots) != sorted(SNAPSHOT_ORDER):
        raise Refused("K04 needs baseline, before and after snapshots")
    paths = {item["snapshot"]["path"] for item in snapshots.values()}
    base = STAGING_PREFIX + run_id + "/"
    if len(paths) != 1:
        raise Refused("host snapshots name different paths")
    if not next(iter(paths)).startswith(base):
        raise Refused("host snapshot path outside " + base)
    try:
        times = [datetime.datetime.fromisoformat(snapshots[label]["snapshot"]["taken_utc"])
                 for label in SNAPSHOT_ORDER]
    except (TypeError, ValueError):
        raise Refused("host snapshot time malformed") from None
    if times != sorted(times):
        raise Refused("host snapshots out of order: baseline, before, after required")
    baseline = snapshots["baseline"]["snapshot"]
    if baseline["mountpoint"] is not False or names_of(baseline) is None:
        raise Refused("baseline snapshot must show the raw pre-run directory")


def after_loss_observation(steps, run_id):
    observation = steps["after-loss"]["observation"]
    attempts = observation.get("attempts")
    if (observation.get("marker") != "zq3-" + run_id + "-after-loss" or
            observation.get("domain") != K04_DOMAIN or not isinstance(attempts, list) or
            len(attempts) != 3 or not all(isinstance(item, dict) and type(item.get("errno")) is int
                                          for item in attempts)):
        raise Refused("after-loss observation malformed")
    return observation


def blocked_errno(row, keys):
    """A blocked session's local refusal errno (EACCES or EHOSTDOWN) on m1.

    m1 is expected to answer the T9 re-read and the T10 quiesce itself, so
    either errno there is taken as a block (fail closed), even though a host
    refusal maps to the same errnos.
    """
    return row is not None and any(row.get(key) in BLOCKED_ERRNOS for key in keys)


# The run sheet's usual guest block capture: `dmesg | grep -E "hfs.*blocked|
# view control worker stopped|timed out behind a recall" || echo no-hfs-block`,
# taken on Rocky after the after-loss step. Either exactly the no-block marker
# or only dmesg lines; anything else is the wrong file and refuses.
NO_HFS_BLOCK = "no-hfs-block"
DMESG_LINE = re.compile(r"\[ *[0-9]+\.[0-9]+\] \S.*")
BLOCKS_LIMIT = 64 << 10
# The guest lines that say a session refuses later operations locally, plus
# the capture's recall-timeout line.
# 035 review: the capture's third pattern counts too (fail closed); it
# names no exporter ERROR, so it also makes the host exchange "other".
BLOCK_MARKERS = (" blocked by ", " view control worker stopped", " timed out behind a recall")


def load_guest_blocks(path, sha256):
    """The guest block capture pinned by digest, as a list of dmesg lines."""
    if not isinstance(sha256, str) or not controller.HASH.fullmatch(sha256):
        raise Refused("exact guest block capture digest required")
    raw = controller.verified_bytes(path, sha256, BLOCKS_LIMIT)
    try:
        lines = raw.decode("ascii").splitlines()
    except UnicodeDecodeError:
        raise Refused("guest block capture is not ASCII") from None
    if lines == [NO_HFS_BLOCK]:
        lines = []
    elif not lines or not all(DMESG_LINE.fullmatch(line) for line in lines):
        raise Refused("guest block capture malformed: dmesg lines or exactly " + NO_HFS_BLOCK)
    return {"sha256": sha256, "lines": lines}


def session_block_lines(blocks, session):
    """The capture's lines saying this session refuses locally."""
    needle = "9p-hfs: session " + session + " "
    return [line for line in blocks["lines"]
            if needle in line and any(marker in line for marker in BLOCK_MARKERS)]


def step_blocks(steps):
    """The T9/T10 steps in which m1 already showed a blocked errno (before the loss)."""
    blocked = []
    if "lost-reply-reread" in steps:
        row = reread_rows(steps["lost-reply-reread"]["observation"]).get(K04_DOMAIN)
        if blocked_errno(row, ["lstat_errno", "listing_errno"]):
            blocked.append("lost-reply-reread")
    if "quiesce" in steps:
        rows = [row for row in steps["quiesce"]["observation"].get("domains", [])
                if isinstance(row, dict) and row.get("index") == K04_DOMAIN]
        if any(blocked_errno(row, ["open_errno", "syncfs_errno"]) for row in rows):
            blocked.append("quiesce")
    return blocked


def probe_validity(steps, observation, session, blocks):
    """Whether the after-loss probe's refusals can be the host's (fail closed).

    A blocked guest session refuses userspace captures (lstat, listdir, open)
    with EACCES and ordinary requests with EHOSTDOWN without sending them,
    and a host refusal maps to the same errnos (permission -> EACCES,
    UNAVAILABLE -> EHOSTDOWN). So the errno alone never shows the probe
    reached the host (zq3-r36 counted three local EACCES as K04, w25):
      vacuous   m1 shows a block: an m1 block line in the capture, or a
                blocked errno on m1 in the T9 re-read or T10 quiesce;
      unproven  no capture (blocks None): nothing but errnos to go on;
      valid     a capture taken after the probe with no m1 block line, and
                no blocked errno on m1 before it.
    The capture cannot date a block line against the probe, so any m1 block
    line counts as vacuous. Only "valid" makes this probe a K04 basis
    (`data-probe`); host_exchange is the other basis (task 035).
    """
    blocked = step_blocks(steps)
    lines = None if blocks is None else session_block_lines(blocks, session)
    if lines:
        blocked.append("guest block line")
    validity = "vacuous" if blocked else ("unproven" if blocks is None else "valid")
    return {"domain": K04_DOMAIN, "session": session, "block_lines": lines,
            "blocked_evidence": blocked,
            "blocked_errno_attempts": [item.get("operation") for item in observation["attempts"]
                                       if item["errno"] in BLOCKED_ERRNOS],
            "validity": validity,
            "probe_reached_host": {"valid": True, "vacuous": False}.get(validity)}


# Task 035: the guest's block line for an exchange the exporter answered
# ERROR 5 (UNAVAILABLE), which the guest maps to -EHOSTDOWN (-112, pc4).
HOST_EXCHANGE_LINE = re.compile(r"9p-hfs: session \S+ blocked by uncertain control result on "
                                r"(?P<operation>[A-Z_]+) \(-112\), exporter ERROR 5; ")
EXPORTER_ERROR = re.compile(r", exporter ERROR ([^,;]+)[,;]")


def host_exchange(lines, prior_blocks):
    """Whether m1's own after-loss exchange reached the exporter (task 035).

    lines are m1's block lines from the capture (None without one);
    prior_blocks the T9/T10 steps in which m1 already looked blocked. Valid
    only for exactly one m1 "blocked by uncertain control result on OP
    (-112), exporter ERROR 5" line with every m1 line on ERROR 5. ERROR 5
    is hfs9p.c's _error_reason(EHOSTDOWN): the endpoint check, a failed
    _native_begin inside the exchange, or the runtime's Unavailable on a
    native read, all only once the runtime endpoint or guest transport is
    gone, failed or fenced (pc4, br4). So it shows the host side answered
    an m1 exchange UNAVAILABLE after the loss; it does not show that no
    native byte moved, and it is m1's (VIEW_WAIT) exchange, not a write.
    The guest prints the session's last recorded ERROR reason. A guest
    session logs its first block only (block_reported), so a block before
    the loss would hide it: m1 blocked in T9/T10 makes this vacuous.
      unproven  no capture; absent  no m1 block line (the data probe decides);
      other     any other m1 line shape; vacuous  m1 blocked before the loss.
    """
    if lines is None or not lines:
        validity = "unproven" if lines is None else "absent"
        return {"validity": validity, "operation": None, "reached_exporter": None, "line": None}
    blocked_by = [line for line in lines if " blocked by " in line]
    errors = [EXPORTER_ERROR.search(line) for line in lines]
    match = HOST_EXCHANGE_LINE.search(blocked_by[0]) if len(blocked_by) == 1 else None
    if match is None or not all(error and error.group(1) == "5" for error in errors):
        validity = "other"
    else:
        validity = "vacuous" if prior_blocks else "valid"
    return {"validity": validity, "operation": match and match.group("operation"),
            "reached_exporter": validity == "valid", "line": blocked_by[0] if match else None}


def names_of(snapshot):
    listing = snapshot["listing"]
    return None if listing["errno"] is not None else sorted(listing["names"])


def k04_checks(observation, snapshots):
    """Guest I/O refused, the marker never reached the host path, no raw change."""
    before, after = snapshots["before"]["snapshot"], snapshots["after"]["snapshot"]
    after_names = names_of(after)
    raw_directory = after["mountpoint"] is False and after_names is not None
    return {"guest_io_refused": all(item["errno"] != 0 for item in observation["attempts"]),
            "marker_absent": after_names is None or observation["marker"] not in after_names,
            "raw_directory_reachable": raw_directory,
            "raw_directory_unchanged": (not raw_directory or
                                        after_names == names_of(snapshots["baseline"]["snapshot"])),
            "host_path_unchanged_during_attempt": names_of(before) == after_names}


K04_LIMITS = [
    "one host path only; another raw path the exporter could reach is not covered",
    "probes m1 only: m0's session is blocked by T9; a blocked m1 makes the probe vacuous",
    "host-exchange basis (035, weaker): the exchange the host side answered UNAVAILABLE is m1's "
    "own (in zq3-r36 its VIEW_WAIT), not the after-loss write, which never left the blocked guest; "
    "that a write would get the same answer rests on reading hfs9p.c, not on an observed write",
    "EACCES/EHOSTDOWN are both a blocked session's local refusal and a mapped host refusal; "
    "the probe counts only with a guest block capture showing no m1 block line (validity), "
    "and the capture's time order against the probe is the run sheet's, not checked here",
    "replacement FUSE/exporter and guest RESUME refusals are recorded separately",
]


def k04_record(output, plan_sha256, snapshot_args, guest_blocks=None):
    """homelabfs-retained9p-k04-after-loss/1 for T11 (G11).

    guest_blocks is the optional (path, sha256) of the guest block capture
    taken after the after-loss step; without it the probe and the host
    exchange stay unproven. k04_basis names the valid basis (or None);
    K04 holds only with a basis and every host check.
    """
    output, plan, state = retained_run(output, plan_sha256)
    refuse_diagnostic_run(plan, state)
    steps = completed_steps(output, state)
    require_steps(steps, ["after-loss"])
    observation = after_loss_observation(steps, plan["run_id"])
    snapshots = {label: load_snapshot(path, sha256, plan["run_id"], label)
                 for label, (path, sha256) in snapshot_args.items()}
    check_snapshot_set(snapshots, plan["run_id"])
    checks = k04_checks(observation, snapshots)
    blocks = None if guest_blocks is None else load_guest_blocks(*guest_blocks)
    session = plan_identity(plan)["sessions"][K04_DOMAIN]
    probe = probe_validity(steps, observation, session, blocks)
    exchange = host_exchange(probe["block_lines"], step_blocks(steps))
    basis = ("data-probe" if probe["validity"] == "valid" else
             "host-exchange" if exchange["validity"] == "valid" else None)
    held = basis is not None and all(checks[key] for key in [
        "guest_io_refused", "marker_absent", "raw_directory_unchanged",
        "host_path_unchanged_during_attempt"])
    return {"version": K04_VERSION, "run_id": plan["run_id"], "acceptance": False,
            "deferred": plan.get("deferred", []), **resumed_of(plan),
            "k04_refusal_observed": held, "k04_basis": basis, "probe": probe,
            "host_exchange": exchange, "checks": checks,
            "guest_blocks": None if blocks is None else {"sha256": blocks["sha256"]},
            "guest": steps["after-loss"], "snapshots": snapshots, "limits": K04_LIMITS}


LEASE_KINDS = ("DOMAIN", "OBJECT", "PAGE", "OTHER")
LEASE_MODES = ("READ", "EXCLUSIVE_DIRTY", "OTHER")
LEASE_ROWS = 8  # viewcontrol.MaxLeaseRows
UUID_RE = re.compile(r"[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}\Z")


def lease_summary(ledger):
    """The controller ledger's token-free lease summary (x35), re-filtered.

    Only the fixed vocabulary, booleans, counts and session UUIDs pass;
    anything else becomes "OTHER"/"INVALID" or is dropped, so a future or
    malformed field can never carry a token into a record or a refusal.
    Evidence that predates x35 (no summary fields) gives an empty summary.
    """
    kinds = ledger.get("LeaseKinds") if isinstance(ledger.get("LeaseKinds"), dict) else {}
    rows = ledger.get("LeaseRows") if isinstance(ledger.get("LeaseRows"), list) else []
    omitted = ledger.get("LeasesOmitted", 0)

    def count(value):
        return value if isinstance(value, int) and not isinstance(value, bool) and value >= 0 else None

    def row(item):
        item = item if isinstance(item, dict) else {}
        domain = item.get("Domain")
        return {"Domain": domain if isinstance(domain, str) and UUID_RE.match(domain) else "INVALID",
                "Kind": item.get("Kind") if item.get("Kind") in LEASE_KINDS else "OTHER",
                "Mode": item.get("Mode") if item.get("Mode") in LEASE_MODES else "OTHER",
                "Targeted": item.get("Targeted") is True, "Active": item.get("Active") is True}
    return {"LeaseKinds": {kind: count(kinds.get(kind)) for kind in LEASE_KINDS if kind in kinds},
            "LeaseRows": [row(item) for item in rows[:LEASE_ROWS]],
            "LeasesOmitted": count(omitted) if len(rows) <= LEASE_ROWS else None}


def quiesced(evidence):
    """C9 cut precondition visible in OBSERVE: no view lease, reservation or recall.

    A refusal also prints the token-free lease summary (x35), so the operator
    can tell a Targeted DOMAIN READ observation lease from PAGE/OBJECT leases.
    """
    ledger = (evidence.get("controller") or {}).get("ledger") or {}
    counts = {key: ledger.get(key) for key in ["Leases", "Reservations", "Tickets", "Sources",
                                               "Recall", "Matches"]}
    if (counts["Leases"] != 0 or counts["Reservations"] != 0 or counts["Recall"] is not False or
            counts["Matches"] is not True):
        raise Refused("post-quiesce OBSERVE still shows view leases/reservations/recall; "
                      "RESTART not issued: " + json.dumps(counts, sort_keys=True) +
                      "; leases: " + json.dumps(lease_summary(ledger), sort_keys=True))
    return counts


def last_bound_sequence(output, state):
    """Highest OBSERVE sequence bound by a released case correlation in this run."""
    highest = 0
    for case in state.get("cases", []):
        if case.get("correlation_sha256"):
            raw = controller.verified_bytes(output / case["name"] / "correlation.json",
                                            case["correlation_sha256"], RECORD_LIMIT)
            highest = max(highest, controller.parse(raw)["host_observe"]["retained"]["sequence"])
    return highest


def command_preconditions(operation, observe, output, state):
    """ARM once before any step; RESTART only on an OBSERVE after the quiesce.

    The controller sets `syscall_batch_success` once every planned case is
    released, so a plan with a declared deferral can ARM after its fewer
    cases; an undeclared missing case never reaches that state.

    OBSERVE carries no timestamp, so "after the quiesce" is checkable only in
    part: the reply must be later than every OBSERVE bound in this run, and the
    printed quiesce completion time tells the operator what it must follow.
    """
    evidence = observe["reply"]["evidence"]
    done = [item["step"] for item in state.get("lifecycle", [])]
    if operation == "arm-lost-reply":
        if not state.get("syscall_batch_success") or done or "lost_reply" in evidence:
            raise Refused("ARM only once, after the released batch and before any lifecycle step")
    if operation != "restart":
        return None
    if done[-1:] != ["quiesce"]:
        raise Refused("RESTART only directly after the guest quiesce step")
    if observe["sequence"] <= last_bound_sequence(output, state):
        raise Refused("RESTART OBSERVE predates an OBSERVE already bound in this run")
    return {**quiesced(evidence), "quiesce_completed_utc": state["lifecycle"][-1].get("completed_utc")}


def client_command(args):
    """Exact client argv from the latest OBSERVE; prints, never executes."""
    output, plan, state = retained_run(args.output, args.sha256)
    for path in [args.runtime_binary, args.control]:
        controller.check_output_path(path)
    observe = load_reply(args.observe, args.observe_sha256)
    reply = observe["reply"]
    evidence = reply.get("evidence") if reply.get("status") == "OBSERVED" else None
    if not isinstance(evidence, dict) or not evidence.get("runtime"):
        raise Refused("command requires an OBSERVED reply")
    last = load_reply(args.last, args.last_sha256) if args.last else observe
    if last["sequence"] < observe["sequence"]:
        raise Refused("last reply predates the OBSERVE")
    argv = [args.runtime_binary, "--control", args.control, "--operation", args.operation,
            "--runtime", evidence["runtime"], "--sequence", str(last["sequence"] + 1)]
    quiesce = None
    if args.operation != "observe":
        evidence = evidence_of(observe, "command")
        quiesce = command_preconditions(args.operation, observe, output, state)
        argv += ["--cut", evidence["cut"], "--epoch", str(evidence["epoch"])]
    if args.lost_intent is not None and args.operation != "arm-lost-reply":
        raise Refused("--lost-intent belongs to arm-lost-reply only")
    if args.operation == "arm-lost-reply":
        argv += ["--session", plan_identity(plan)["sessions"][0], "--lost-operation", "CALL"]
        # Only a runtime built with the d44 filter accepts --lost-intent; an
        # older admitted candidate refuses the flag, so it stays opt-in.
        if args.lost_intent is not None:
            argv += ["--lost-intent", args.lost_intent]
    return {"argv": argv, "operation": args.operation, "sequence": last["sequence"] + 1,
            "lost_intent": args.lost_intent, "quiesce": quiesce,
            "deferred": plan.get("deferred", []), **resumed_of(plan),
            "execution_authorized": False, "acceptance": False}


def write_record(path, value):
    """Exclusive 0600 record (never overwritten), synced with its directory."""
    controller.check_output_path(path)
    path = Path(path)
    controller.check_output_parent(path)
    raw = controller.canonical(value)
    if len(raw) > RECORD_LIMIT:
        raise Refused("record exceeds the 512 KiB correlation bound")
    fd = os.open(path, os.O_CREAT | os.O_EXCL | os.O_WRONLY | os.O_NOFOLLOW, 0o600)
    with os.fdopen(fd, "wb") as stream:
        stream.write(raw)
        stream.flush()
        os.fsync(stream.fileno())
    controller.fsync_directory(path.parent)
    return controller.digest(raw)


def pinned(parser, name, required=True):
    parser.add_argument("--" + name, required=required)
    parser.add_argument("--" + name + "-sha256", required=required)


def arguments(argv=None):
    parser = argparse.ArgumentParser(description=__doc__,
                                     formatter_class=argparse.RawDescriptionHelpFormatter)
    sub = parser.add_subparsers(dest="action", required=True)
    commands = {name: sub.add_parser(name) for name in ["case", "lost-reply", "k04", "command"]}
    for name, command in commands.items():
        command.add_argument("--output", required=True, help="controller run directory")
        command.add_argument("--sha256", required=True, help="exact batch plan digest")
        if name != "command":
            command.add_argument("--record", required=True, help="new record path")
    commands["case"].add_argument("--case", required=True, choices=controller.CASES)
    for name in ["baseline", "retained"]:
        pinned(commands["case"], name)
    for name in ["before", "armed", "after"]:
        pinned(commands["lost-reply"], name)
    for name in ["before", "after"]:
        pinned(commands["k04"], name)
    pinned(commands["k04"], "baseline")
    # w25: the guest block capture after the after-loss step; without it the
    # T11 probe is recorded unproven and the K04 record never holds.
    pinned(commands["k04"], "guest-blocks", required=False)
    command = commands["command"]
    command.add_argument("--operation", required=True, choices=["observe", "arm-lost-reply", "restart"])
    command.add_argument("--runtime-binary", required=True)
    command.add_argument("--control", required=True)
    command.add_argument("--lost-intent", choices=LOST_REPLY_INTENTS,
                         help="arm-lost-reply only: drop just this guest intent opcode's CALL reply")
    pinned(command, "observe")
    pinned(command, "last", required=False)
    return parser.parse_args(argv)


def build(args):
    """The record for one correlating action."""
    if args.action == "case":
        return case_record(args.output, args.sha256, args.case,
                           load_reply(args.baseline, args.baseline_sha256),
                           load_reply(args.retained, args.retained_sha256))
    if args.action == "lost-reply":
        return lost_reply_record(args.output, args.sha256,
                                 load_reply(args.before, args.before_sha256),
                                 load_reply(args.armed, args.armed_sha256),
                                 load_reply(args.after, args.after_sha256))
    blocks = None
    if args.guest_blocks is not None or args.guest_blocks_sha256 is not None:
        if args.guest_blocks is None or args.guest_blocks_sha256 is None:
            raise Refused("--guest-blocks and --guest-blocks-sha256 go together")
        blocks = (args.guest_blocks, args.guest_blocks_sha256)
    return k04_record(args.output, args.sha256, {label: (getattr(args, label), getattr(args, label + "_sha256"))
                                                 for label in SNAPSHOT_ORDER}, blocks)


def main(argv=None):
    args = arguments(argv)
    if args.action == "command":
        print(json.dumps(client_command(args), sort_keys=True))
        return 0
    value = build(args)
    sha256 = write_record(args.record, value)
    # Case records keep their closed host-correlation/1 shape (controller.py
    # binds it); the T9/T11 records carry the plan's deferral, echoed here.
    summary = {"record": args.record, "record_sha256": sha256, "version": value["version"],
               "acceptance": False}
    if "deferred" in value:
        summary["deferred"] = value["deferred"]
    print(json.dumps(summary, sort_keys=True))
    return 0


if __name__ == "__main__":
    try:
        sys.exit(main())
    except (OSError, ValueError, KeyError, TypeError, Refused) as failure:
        print("refuse: " + type(failure).__name__ + ": " + str(failure), file=sys.stderr)
        sys.exit(1)
