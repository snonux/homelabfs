#!/usr/bin/env python3
"""Stand-in for a fill's private sh/p10-argv.py (task 625 tests only).

p10-argv.py --operation OP CMD.json: the argv of one `correlate.py command`
output as a shell-quoted string, only for that operation and never an
authorised execution.
"""
import json
import shlex
import sys

if len(sys.argv) != 4 or sys.argv[1] != "--operation":
    sys.exit("usage: p10-argv.py --operation OP FILE")
value = json.load(open(sys.argv[3]))
if value.get("operation") != sys.argv[2] or value.get("execution_authorized") is not False:
    sys.exit("p10-argv: refuse: not a %s command" % sys.argv[2])
argv = value["argv"]
if argv[argv.index("--operation") + 1] != sys.argv[2]:
    sys.exit("p10-argv: refuse: argv operation differs")
print(shlex.join(argv))
