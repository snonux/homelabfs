#!/usr/bin/env python3
"""zq3-r30 Phase 8 (after the batch fill): the T6, T7 and T8 guest requests. Workstation only.

From zq3-r14 (run ID and template pins renamed; be4 widened the
lock-probe budgets to case 150 s / overall 240 s and changed the pod
fixture pin in the templates; zq3-r1 to zq3-r3 left these
fills to hand edits). Takes the
m0/m1 mount IDs from the filled, checked controller batch plan (pinned by
its SHA256; every request must carry the same IDs) and the Phase 3 pod
rootfs manifest digest, and fills the three pinned templates:
  lock-m0.json      T6 lock probe on m0 (run ID zq3-r30)
  lock-m1-t8.json   T8 refusal probe naming m1 (run ID zq3-r30-t8)
  pod-request.json  T7 pod request, homelabfs-retained9p-pod/2 with the e94
                    runtime_nevra pins (skipped when POD_MANIFEST is "skip", A8 declined)
Each template's mountpoint/tag must equal the plan's mount, and only the
placeholder fields change. Outputs are new 0600 files in OUT_DIR, never
overwritten. Prints the written files with their SHA256. Nothing is contacted.
"""
import hashlib
import json
import os
import re
import sys

D = "/home/paul/tmp/claude/hfs-xz3-20261211-r30/zq3-r30-fill"
TEMPLATES = {
    "lock-m0.json": (D + "/run-inputs/lock-probe-m0.TEMPLATE.json",
                     "0dde5150c200f6381747f5794a5b7cf03e54b4b0d914ba02e95cca8591d02135"),
    "lock-m1-t8.json": (D + "/run-inputs/lock-probe-m1-T8-refusal.TEMPLATE.json",
                        "7e145157a805f658551d11f9aec2e9e391266bf09ffe910b8b7c0a00a2017a74"),
    "pod-request.json": (D + "/pod/pod-request.TEMPLATE.json",
                         "636b71963a50451ca627e4571218eba3ce4aa52b1ccfc84b0279bf3de66bff8a"),
}
HASH = re.compile(r"[0-9a-f]{64}\Z")


def fail(message):
    sys.exit("p10-requests: " + message)


def pinned_json(path, sha256):
    with open(path, "rb") as stream:
        raw = stream.read()
    if hashlib.sha256(raw).hexdigest() != sha256:
        fail("pinned input changed: " + path)
    return json.loads(raw)


def plan_mounts(plan):
    """[(path, tag, mount_id)] for m0 and m1, identical in every request."""
    seen = {json.dumps([[m["path"], m["tag"], m["mount_id"]] for m in r["mounts"]]) for r in plan["requests"]}
    if len(seen) != 1:
        fail("batch plan requests disagree on the mounts")
    mounts = json.loads(seen.pop())
    if len(mounts) != 2 or not all(type(m[2]) is int and m[2] > 0 for m in mounts):
        fail("batch plan must hold two filled positive mount IDs")
    return mounts


def fill_lock(template, mount):
    path, tag, mount_id = mount
    if [template.get("mountpoint"), template.get("tag"), template.get("mount_id")] != [
            path, tag, "PHASE8_M{}_MOUNT_ID".format(path[-1])]:
        fail("lock template does not name the plan mount " + path)
    return dict(template, mount_id=mount_id)


def fill_pod(template, m0, manifest):
    if template.get("m0") != {"mount_id": "PHASE8_M0_MOUNT_ID", "tag": m0[1]} or \
            template.get("rootfs_manifest_sha256") != "PHASE3_POD_MANIFEST_SHA256":
        fail("pod template placeholders differ")
    return dict(template, m0={"mount_id": m0[2], "tag": m0[1]}, rootfs_manifest_sha256=manifest)


def write_new(path, value):
    raw = (json.dumps(value, indent=1, sort_keys=True) + "\n").encode()
    fd = os.open(path, os.O_WRONLY | os.O_CREAT | os.O_EXCL | os.O_NOFOLLOW, 0o600)
    with os.fdopen(fd, "wb") as stream:
        stream.write(raw)
    return hashlib.sha256(raw).hexdigest()


def main(argv):
    if len(argv) != 5:
        sys.exit("usage: p10-requests.py BATCH_PLAN BATCH_PLAN_SHA256 POD_MANIFEST_SHA256|skip OUT_DIR")
    plan_path, plan_sha256, manifest, out = argv[1:]
    if manifest != "skip" and not HASH.match(manifest):
        fail("pod manifest must be SHA256 hex or skip")
    with open(plan_path, "rb") as stream:
        raw = stream.read()
    if hashlib.sha256(raw).hexdigest() != plan_sha256:
        fail("batch plan bytes differ from the pinned SHA256")
    m0, m1 = plan_mounts(json.loads(raw))
    outputs = {"lock-m0.json": fill_lock(pinned_json(*TEMPLATES["lock-m0.json"]), m0),
               "lock-m1-t8.json": fill_lock(pinned_json(*TEMPLATES["lock-m1-t8.json"]), m1)}
    if manifest != "skip":
        outputs["pod-request.json"] = fill_pod(pinned_json(*TEMPLATES["pod-request.json"]), m0, manifest)
    for name in outputs:
        if os.path.lexists(os.path.join(out, name)):
            fail("output exists: " + name)
    report = {name: write_new(os.path.join(out, name), value) for name, value in outputs.items()}
    print(json.dumps({"written": report, "m0_mount_id": m0[2], "m1_mount_id": m1[2]}, sort_keys=True))
    return 0


if __name__ == "__main__":
    sys.exit(main(sys.argv))
