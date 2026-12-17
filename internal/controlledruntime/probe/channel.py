# Persistent observer channel server (task r45). Executed with python3 -I
# through the pinned SSH channel, one process per channel. The daemon prepends
# PROBE, the exact embedded installed probe source (installed.py). Every request
# executes that probe afresh in phase mode: nothing is cached between requests.
# Requests are one line each, {"nonce":"<64 hex>","seq":N}, with seq counting
# from 1 and no nonce repeated back to back; anything else ends the channel.
import io, json, re, signal, sys, time
REQUEST = re.compile(rb'\{"nonce":"([0-9a-f]{64})","seq":([1-9][0-9]{0,17})\}\n\Z')
if sys.argv[1:] != ['serve']:
    raise ValueError('channel invocation')
out, inp = sys.stdout.buffer, sys.stdin.buffer
code = compile(PROBE, '<installed-probe>', 'exec')

def send(record):
    out.write(json.dumps(record, separators=(',', ':'), sort_keys=True).encode('ascii') + b'\n')
    out.flush()

send({'channel': 'homelabfs-observer-channel/1'})
expected, last = 1, None
while True:
    line = inp.readline(256)
    if not line:
        break
    match = REQUEST.match(line)
    if not match or int(match.group(2)) != expected or match.group(1) == last:
        raise ValueError('channel request')
    expected, last = expected + 1, match.group(1)
    reply = {'nonce': match.group(1).decode('ascii'), 'seq': int(match.group(2))}
    captured, saved = io.StringIO(), (sys.stdout, sys.argv)
    started = time.monotonic_ns()
    try:
        sys.stdout, sys.argv = captured, ['-c', 'phase']
        exec(code, {'__name__': '__main__', '__builtins__': __builtins__})
        reply['observation'] = captured.getvalue()
    except Exception as error:
        reply['error'] = type(error).__name__ + ': ' + str(error)
    finally:
        signal.alarm(0)
        sys.stdout, sys.argv = saved
    reply['work_ns'] = time.monotonic_ns() - started
    send(reply)
