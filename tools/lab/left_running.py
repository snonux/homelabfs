"""What a test left running in its own directory.

A test that kills a driver or a tool on purpose leaves the call that had begun:
it is in another session, goes on, and still writes into the test's directory
while that is removed (rmtree: "Directory not empty", once under load in
test_fence_dry_run.py). So a test waits for what it left before it cleans, and
its cleanup ends what is still there and waits until it is gone.

A process belongs to a directory when its environment, its command line or its
working directory names it, up to a path boundary (/tmp/x1 is not /tmp/x12).
That is read from /proc; where there is none (not Linux) nothing is known, and
the functions find nothing.

end() sends SIGKILL, so every function here refuses (ValueError, before it looks
at any process) a directory that is not a test's own: see checked(). This
process and its ancestors are never found, whatever they name. A process is
looked at a second time right before the signal, through a pidfd where the
system has one, so that a PID that was given to another process is not hit.
"""
import os
import re
import signal
import stat
import tempfile
import time

# mkdtemp ends a name with eight of these characters.
MADE = re.compile(r'.*[a-z0-9_]{8}')


def checked(directory):
    """DIRECTORY as a string if it is a test's own, else ValueError: an absolute, normalised
    path of an existing directory (no link) of this user, strictly below the temporary
    directory, with a name that ends as mkdtemp's do, and not the working directory of this
    process or a parent of it. '', '/', a home or the temporary directory itself would name
    every process of the user."""
    d, tmp = os.fspath(directory), tempfile.gettempdir()

    def no(why):
        raise ValueError('left_running: %r is refused: %s' % (d, why))
    if not isinstance(d, str) or not os.path.isabs(d) or os.path.normpath(d) != d or d.startswith('//'):
        no('no absolute, normalised path')
    if os.path.normpath(tmp) != tmp or tmp == '/' or not d.startswith(tmp + '/'):
        no('not below the temporary directory %r' % tmp)
    if not MADE.fullmatch(os.path.basename(d)):
        no('its name does not end as a name of mkdtemp')
    try:
        st = os.lstat(d)
    except OSError as e:
        no(str(e))
    if not stat.S_ISDIR(st.st_mode) or st.st_uid != os.geteuid():
        no('no directory of this user')
    try:
        cwd = os.getcwd()
    except OSError:
        cwd = ''
    if cwd == d or cwd.startswith(d + '/'):
        no('the working directory of this process is in it')
    return d


def _stat(pid):
    """(parent, start time) of PID from /proc/PID/stat; None if it is gone."""
    try:
        with open('/proc/%d/stat' % pid, 'rb') as f:
            fields = f.read().rsplit(b')', 1)[1].split()
        return int(fields[1]), int(fields[19])
    except (OSError, IndexError, ValueError):
        return None


def _ancestors():
    """This process and those above it."""
    found, pid = set(), os.getpid()
    while pid > 0 and pid not in found:
        found.add(pid)
        s = _stat(pid)
        pid = s[0] if s else 0
    return found


def _names(pid, directory):
    name = re.compile(rb'(?:^|[\0=:\s\'"])' + re.escape(os.fsencode(directory)) + rb'(?=$|[/\0:\s\'"])')
    try:
        cwd = os.readlink('/proc/%d/cwd' % pid)
        if cwd == directory or cwd.startswith(directory + '/'):
            return True
        for part in ('environ', 'cmdline'):
            with open('/proc/%d/%s' % (pid, part), 'rb') as f:
                if name.search(f.read()):
                    return True
    except OSError:  # it ended, it is a zombie, or it is another user's
        pass
    return False


def _found(directory, but=()):
    """{pid: start time} of the processes that name DIRECTORY (checked by the caller)."""
    skip = _ancestors() | {int(p) for p in but}
    try:
        all_pids = [int(n) for n in os.listdir('/proc') if n.isdigit()]
    except OSError:
        return {}
    found = {}
    for p in all_pids:
        s = _stat(p)
        if p not in skip and s and _names(p, directory) and _stat(p) == s:
            found[p] = s[1]
    return found


def pids(directory, but=()):
    """The processes that name DIRECTORY, without this one, its ancestors and those in BUT."""
    return sorted(_found(checked(directory), but))


def wait(directory, seconds, but=()):
    """Waits until nothing names DIRECTORY any more, at most SECONDS; returns what still does."""
    directory, end_at = checked(directory), time.monotonic() + seconds
    while True:
        left = sorted(_found(directory, but))
        if not left or time.monotonic() >= end_at:
            return left
        time.sleep(0.02)


def _same(pid, start, directory):
    """The second look: PID is still the process that was found, and no ancestor."""
    s = _stat(pid)
    return bool(s) and s[1] == start and pid not in _ancestors() and _names(pid, directory)


def _kill(pid, start, directory):
    """SIGKILL for the process that was found as PID with START, and for no other. With a
    pidfd the look after it was opened says which process it holds; without one a PID that
    is reused between the look and the signal could still be hit."""
    try:
        fd = os.pidfd_open(pid) if hasattr(os, 'pidfd_open') else None
    except OSError:
        return
    try:
        if not _same(pid, start, directory):
            return
        if fd is None:
            os.kill(pid, signal.SIGKILL)
        else:
            signal.pidfd_send_signal(fd, signal.SIGKILL)
    except OSError:
        pass
    finally:
        if fd is not None:
            os.close(fd)


def end(directory, seconds=20):
    """For a cleanup: kills what still names DIRECTORY and waits until it is gone. Returns
    what could not be ended, which the caller must not pass over."""
    directory, end_at = checked(directory), time.monotonic() + seconds
    while True:
        left = _found(directory)
        if not left or time.monotonic() >= end_at:
            return sorted(left)
        for pid, start in left.items():
            _kill(pid, start, directory)
        time.sleep(0.02)
