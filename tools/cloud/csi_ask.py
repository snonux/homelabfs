"""Asks one host API once, from a worker: stdin is the call as JSON, stdout the answer.

It runs on the worker with its own Python and nothing else. The real driver has no call that
repeats an old request, and the cases need one (docs/design/Canary-plan/10-csi-cases.md, K03-stale). Its
source port is reserved, as the host demands, and below the driver's own (from 512).
"""
import json
import random
import socket
import ssl
import struct
import sys


def exact(conn, size):
    data = b''
    while len(data) < size:
        part = conn.recv(size - len(data))
        if not part:
            raise ConnectionError('the host closed the connection')
        data += part
    return data


def dial(host, port):
    ports = list(range(300, 500))
    random.shuffle(ports)
    for local in ports:
        try:
            return socket.create_connection((host, port), 60, ('', local))
        except OSError as err:
            if err.errno not in (98, 99):  # in use, or this pair is still in TIME_WAIT
                raise
    raise OSError('no reserved port is free')


def ask(call):
    where = call['credentials']
    context = ssl.create_default_context(ssl.Purpose.SERVER_AUTH, cafile=where + '/host-ca.crt')
    context.minimum_version = ssl.TLSVersion.TLSv1_3
    context.load_cert_chain(where + '/node.crt', where + '/node.key')
    body = json.dumps({'Version': 1, 'Operation': call['operation'], 'Request': call['request']}, separators=(',', ':')).encode()
    with context.wrap_socket(dial(call['host'], call['port']), server_hostname=call['host']) as conn:
        conn.settimeout(120)
        conn.sendall(struct.pack('>I', len(body)) + body)
        return json.loads(exact(conn, struct.unpack('>I', exact(conn, 4))[0]))


if __name__ == '__main__':
    try:
        print(json.dumps(ask(json.load(sys.stdin))))
    except (OSError, ssl.SSLError) as err:
        print(json.dumps({'Error': {'Code': 'unreachable', 'Reason': f'{type(err).__name__}: {err}'}}))
