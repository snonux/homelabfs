"""Test-only wrapper: run the real guest-lock-probe.py with injected faults.

It replaces two things the local machine lacks: the 9p line in
/proc/self/mountinfo, and system calls that fail on request. Everything else
(the lock operations, the forked workers, the exit status) is the real script,
which therefore needs no test switch. HFS_LOCK_FAULTS is one JSON object:

  script, root, tag, mount_id  the script and the fake 9p mount
  log                          gets one "PID NAME" line per failed close, and
                               one per retry of its freed number
  closes, child_closes         {NAME: errno} to fail in the parent / a worker
  close_signals                {NAME: signal} sent to the parent just before
                               its first close of NAME
  lockf, flock                 "noop", "EINTR", "KeyError" or "kill" (SIGKILL
                               to the caller itself), parent only
  child_lockf, child_flock     the same, workers only
  entry                        builtin exception raised by the mountinfo read
  signal                       signal sent to the parent at its first lock call

NAME is the basename of the open file, or "root" for the mount root.
"""
import builtins
import errno
import fcntl
import io
import json
import os
import runpy
import signal
import sys

faults = json.loads(os.environ["HFS_LOCK_FAULTS"])
parent = os.getpid()
real_open, real_close = builtins.open, os.close
failed = {}
real_locks = {"lockf": fcntl.lockf, "flock": fcntl.flock}


def fake_open(path, *args, **kwargs):
    if path != "/proc/self/mountinfo":
        return real_open(path, *args, **kwargs)
    if faults.get("entry"):
        raise getattr(builtins, faults["entry"])("injected setup crash")
    return io.StringIO("%d 1 0:1 / %s rw - 9p %s rw\n" % (
        faults["mount_id"], faults["root"], faults["tag"]))


def fake_close(fd):
    """Really close fd, as Linux does even when it reports an error, then fail."""
    wanted = faults.get("closes" if os.getpid() == parent else "child_closes") or {}
    signals = faults.get("close_signals", {}) if os.getpid() == parent else {}
    name = None
    if wanted or signals:
        try:
            target = os.readlink("/proc/self/fd/%d" % fd)
            name = "root" if target == faults["root"] else os.path.basename(target)
        except OSError:
            name = failed.get(fd)  # a retry, unless the number was reused
    if name in signals:
        os.kill(parent, signals.pop(name))
    if name in wanted:
        failed[fd] = name
        with real_open(faults["log"], "a", encoding="ascii") as stream:
            stream.write("%d %s\n" % (os.getpid(), name))
        real_close(fd)
        raise OSError(wanted[name], os.strerror(wanted[name]))
    real_close(fd)


def fake_lock(name):
    def call(*args):
        mine = os.getpid() == parent
        if mine and faults.get("signal"):
            os.kill(parent, faults.pop("signal"))
        fault = faults.get(name if mine else "child_" + name)
        if fault == "noop":
            return None
        if fault == "EINTR":
            raise InterruptedError(errno.EINTR, os.strerror(errno.EINTR))
        if fault == "KeyError":
            raise KeyError("injected crash")
        if fault == "kill":
            os.kill(os.getpid(), signal.SIGKILL)
        return real_locks[name](*args)
    return call


builtins.open, os.close = fake_open, fake_close
fcntl.lockf, fcntl.flock = fake_lock("lockf"), fake_lock("flock")
sys.argv = [faults["script"]]
runpy.run_path(faults["script"], run_name="__main__")
