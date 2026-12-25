"""What a test left running in its own directory.

A test that kills a driver or a tool on purpose leaves the call that had begun:
it is in another session, goes on, and still writes into the test's directory
while that is removed (rmtree: "Directory not empty", once under load in
test_fence_dry_run.py). So a test waits for what it left before it cleans, and
its cleanup ends what is still there and waits until it is gone.

A process belongs to a directory when its environment, its command line or its
working directory names it. That is read from /proc; where there is none (not
Linux) nothing is known, and the functions find nothing.
"""
import os
import signal
import time


def _names(pid, directory):
    try:
        if os.readlink('/proc/%d/cwd' % pid).startswith(directory):
            return True
        for name in ('environ', 'cmdline'):
            with open('/proc/%d/%s' % (pid, name), 'rb') as f:
                if directory.encode() in f.read():
                    return True
    except OSError:  # it ended, it is a zombie, or it is another user's
        pass
    return False


def pids(directory, but=()):
    """The processes that name DIRECTORY, without this one and those in BUT."""
    directory, skip = str(directory), {os.getpid(), *(int(p) for p in but)}
    try:
        found = [int(n) for n in os.listdir('/proc') if n.isdigit()]
    except OSError:
        return []
    return sorted(p for p in found if p not in skip and _names(p, directory))


def wait(directory, seconds, but=()):
    """Waits until nothing names DIRECTORY any more, at most SECONDS; returns what still does."""
    end = time.monotonic() + seconds
    while True:
        left = pids(directory, but)
        if not left or time.monotonic() >= end:
            return left
        time.sleep(0.02)


def end(directory, seconds=20):
    """For a cleanup: kills what still names DIRECTORY and waits until it is gone. Returns
    what could not be ended, which the caller must not pass over."""
    end_at = time.monotonic() + seconds
    while True:
        left = pids(directory)
        if not left or time.monotonic() >= end_at:
            return left
        for p in left:
            try:
                os.kill(p, signal.SIGKILL)
            except OSError:
                pass
        time.sleep(0.02)
