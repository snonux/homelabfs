"""Test-only: run the real guest-lock-probe.py with code or a fault injected.

Arguments: SCRIPT ROOT MOUNT_ID LOG. Only the 9p line in /proc/self/mountinfo
is fake. Two environment variables choose what else happens:

  HFS_LOCK_CODE  Python run before the script, using the names defined here;
                 it can replace system calls such as os.close
  HFS_LOCK_FIRE  JSON {"who": "P" or "W", "line": N or "function": NAME plus
                 "text": the line's stripped source, "action": Python}; runs
                 the action once in each process, just before that line.
                 If the action raises, Python stops tracing that process.
                 {"collect": true} logs every line reached instead
"""
import builtins
import errno
import fcntl
import io
import json
import linecache
import os
import runpy
import select
import signal
import socket
import sys
import time

script, root, mount_id, log_path = sys.argv[1:5]
PARENT = os.getpid()
real_open, real_close = builtins.open, os.close
fire = json.loads(os.environ.get("HFS_LOCK_FIRE", "{}"))
fired, seen = [], set()


def log(*words):
    with real_open(log_path, "a", encoding="utf-8") as stream:
        stream.write(" ".join(map(str, (os.getpid(),) + words)) + "\n")


def who():
    return "P" if os.getpid() == PARENT else "W"


def name(fd):
    try:
        target = os.readlink("/proc/self/fd/%d" % fd)
    except OSError:
        return None
    return "root" if target == root else os.path.basename(target)


def fake_open(path, *args, **kwargs):
    if path != "/proc/self/mountinfo":
        return real_open(path, *args, **kwargs)
    return io.StringIO("%s 1 0:1 / %s rw - 9p hfs-test rw\n" % (mount_id, root))


def wanted(frame):
    if fire["who"] != who():
        return False
    if "line" in fire:
        return frame.f_lineno == fire["line"]
    return (frame.f_code.co_name == fire["function"]
            and linecache.getline(script, frame.f_lineno).strip() == fire["text"])


def trace(frame, event, _):
    if frame.f_code.co_filename != script:
        return None
    if event == "line" and frame.f_code.co_name != "<module>":
        if fire.get("collect"):
            if (who(), frame.f_lineno) not in seen:
                seen.add((who(), frame.f_lineno))
                log("line", who(), frame.f_lineno, frame.f_code.co_name)
        elif os.getpid() not in fired and wanted(frame):
            fired.append(os.getpid())
            log("fired", who(), frame.f_lineno)
            # A code object, not source: CPython 3.13 runs exec(str) through
            # run_eval_code_obj, which marks a KeyboardInterrupt raised here as
            # unhandled, so the interpreter re-kills itself with SIGINT at exit
            # even after the probe caught it and returned its own status.
            exec(compile(fire["action"], "<HFS_LOCK_FIRE>", "exec"), globals())
    return trace


builtins.open = fake_open
exec(os.environ.get("HFS_LOCK_CODE", ""))
if fire:
    sys.settrace(trace)
sys.argv = [script]
runpy.run_path(script, run_name="__main__")
