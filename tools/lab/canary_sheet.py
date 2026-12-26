#!/usr/bin/env python3
"""canary_sheet.py (task yk5, CN10): the steps of docs/lab/Canary-run.md, as data.

Each command block of the run sheet begins with a line like

    ```bash step=NAME on=both rc=0,3 last="RESULT GOOD look" wants="REGEX" wait=600 tty=1

  on     both: on the lab and in the rehearsal; lab: only on the lab (why= says
         why); bad: only on a way back or in a bad case
  rc     the exit statuses with which the sheet goes on
  last   how the last line of the output begins; RUN stands for the run's name
  wants  a regular expression that one line of the output must hold
  wait   the seconds for which the block is repeated until all of that is true
  again  a regular expression: only a last line that it finds is tried again (with
         wait); any other wrong answer, as a refusal, ends the step at once
  tty    1: the command wants a terminal, and the run's name typed there

canary-rehearse.sh runs the blocks by it; test_canary_run_sheet.py compares it
with the scripts.

  canary_sheet.py steps SHEET          the names of the steps for `both`, `lab` and `bad`: NAME ON WHY
  canary_sheet.py block SHEET NAME     the block's commands
  canary_sheet.py good SHEET NAME RUN RC OUTPUT
                                       0 if the answer in the file OUTPUT is the sheet's, else 1 and why;
                                       3 and why if the sheet does not try again after it

Exit status: 0, 1 and 3 (good: not the sheet's answer), 2 usage or a sheet that is not understood.
"""
import re
import shlex
import sys

KEYS = {'step', 'on', 'rc', 'last', 'wants', 'wait', 'again', 'tty', 'why'}


class Bad(Exception):
    pass


def step_of(line, body):
    fields = {}
    for word in shlex.split(line[len('```bash'):]):
        key, eq, value = word.partition('=')
        if not eq or key not in KEYS or key in fields:
            raise Bad('%s: the word %r' % (line, word))
        fields[key] = value
    if not re.fullmatch(r'[A-Za-z0-9-]+', fields.get('step', '')) or fields.get('on') not in ('both', 'lab', 'bad'):
        raise Bad('%s: no step=NAME on=both|lab|bad' % line)
    if (fields['on'] == 'lab') != ('why' in fields) or not re.fullmatch(r'\d(,\d)*', fields.get('rc', '')):
        raise Bad('%s: rc=N[,N], and why= for on=lab' % line)
    if 'again' in fields and not int(fields.get('wait', 0)):
        raise Bad('%s: again= without wait=' % line)
    return {'name': fields['step'], 'on': fields['on'], 'rc': [int(n) for n in fields['rc'].split(',')], 'last': fields.get('last', ''),
            'wants': fields.get('wants', ''), 'wait': int(fields.get('wait', 0)), 'again': fields.get('again', ''), 'tty': fields.get('tty') == '1', 'why': fields.get('why', ''),
            'body': body}


def steps(path):
    """The steps in the order of the sheet."""
    out, name, body = [], None, []
    with open(path) as f:
        for line in f.read().splitlines():
            if name is None and line.startswith('```'):
                if not line.startswith('```bash step='):
                    raise Bad('%s: a block that is no step' % line)
                name, body = line, []
            elif line == '```' and name is not None:
                out.append(step_of(name, '\n'.join(body) + '\n'))
                name = None
            elif name is not None:
                body.append(line)
    names = [s['name'] for s in out]
    if name is not None or not out or len(set(names)) != len(names):
        raise Bad('a block without its end, a name twice, or no step')
    return out


def one(path, name):
    for s in steps(path):
        if s['name'] == name:
            return s
    raise Bad('no step %s' % name)


def why_not(step, run, rc, text):
    """'' if the answer is the sheet's, else what is not."""
    lines = [l for l in text.replace('\r', '').splitlines() if l.strip()]
    last = lines[-1] if lines else ''
    want = re.sub(r'(?<!DRY )\bRUN\b', run, step['last'])
    if rc not in step['rc']:
        return 'status %d, not %s; last line: %s' % (rc, ' or '.join(map(str, step['rc'])), last)
    if not last.startswith(want):
        return 'the last line is %r and does not begin with %r' % (last, want)
    if step['wants'] and not any(re.search(step['wants'], l) for l in lines):
        return 'no line holds %r' % step['wants']
    return ''


def ends(step, text):
    """Is the wrong answer TEXT one that is not tried again?"""
    lines = [l for l in text.replace('\r', '').splitlines() if l.strip()]
    return bool(step['again']) and not re.search(step['again'], lines[-1] if lines else '')


def main(argv):
    try:
        if len(argv) == 2 and argv[0] == 'steps':
            for s in steps(argv[1]):
                print(s['name'], s['on'], s['why'])
        elif len(argv) == 3 and argv[0] == 'block':
            sys.stdout.write(one(*argv[1:])['body'])
        elif len(argv) == 3 and argv[0] in ('wait', 'tty'):
            print(int(one(*argv[1:])[argv[0]]))
        elif len(argv) == 3 and argv[0] == 'again':
            print(one(*argv[1:])['again'])
        elif len(argv) == 6 and argv[0] == 'good':
            with open(argv[5], errors='replace') as f:
                text = f.read()
            step = one(argv[1], argv[2])
            why = why_not(step, argv[3], int(argv[4]), text)
            if why:
                print(why)
                return 3 if ends(step, text) else 1
        else:
            print('Usage: canary_sheet.py steps SHEET | {block|wait|again|tty} SHEET NAME | good SHEET NAME RUN RC OUTPUT', file=sys.stderr)
            return 2
    except (Bad, OSError, ValueError) as e:
        print('REFUSED %s' % e, file=sys.stderr)
        return 2
    return 0


if __name__ == '__main__':
    sys.exit(main(sys.argv[1:]))
