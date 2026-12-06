#!/usr/bin/env python3
"""Lint every f3 command string in a run sheet (and session.sh) for csh-unsafe syntax (cu4, R29-2).

f3's login shell is tcsh: ssh hands the joined arguments of `f3 …` (and the
session's `tf3`, `f3m`, `f3o` and `f3a` wrappers) to `tcsh -c`. zq3-r29's
attempt 2 lost f3's swap that way: tcsh read the `2>&1` in
`f3 'doas -n swapoff -a 2>&1 && doas -n swapon -a 2>&1'` as the argument
`2` plus `>& 1`, so swapoff failed on "2" after removing the device and
swapon never ran. This tool rebuilds, line by line, the string tcsh
receives:
- single-quoted text goes as it is;
- text bash expands locally ($VAR, $(…), `…` outside single quotes) becomes
  the placeholder X, because tcsh only sees the expansion;
- bash redirections, pipes and comments after the f3 words stay local and
  end the string;
- `tf3 LABEL SEQUENCE F3-ARGS…` sends only F3-ARGS (LABEL and SEQUENCE are
  the wrapper's own).
Inside that string, a single-quoted `sh -c '…'` body reaches sh as it is
and is skipped, except for `!` (below). A double-quoted `sh -c "…"` body is
NOT safe: tcsh still expands `$var` and backquotes inside double quotes
before sh sees it (`doas -n sh -c "y=1; echo $y"` aborts with "y:
Undefined variable." and the rest of the string never runs; review round 1).
So such a body must hold no `$` and no backquote; its other text is
quoted for tcsh and passed to sh as it is. Anywhere in the string,
including both kinds of quotes, tcsh's history substitution applies:
- `!` before anything but white space or `=` (`a!b`: "Event not found.").
Outside the skipped bodies the string must avoid:
- a digit before > (`2>`, `2>&1`, `2>/dev/null`): csh reads `2` as an argument;
- `&>` (bash's "both to a file"; csh's form is `>&`);
- `${…:-…}` defaults (csh has no such modifier: "Bad : modifier");
- $(…): csh has no command substitution in that form;
- << here documents;
- sh control flow (if … then … fi, for/while … do … done, case … esac);
- VAR=value prefixes (csh needs `env VAR=value cmd`);
- `export` (not a csh builtin; csh has setenv);
- sh `{ …; }` grouping (csh has none);
- `>|` (sh's noclobber override; csh reads `>` and then a pipe);
- unquoted glob characters * ? [: sh passes an unmatched glob as it is,
  but csh aborts the command with "No match".
Backquotes and `|&` are valid csh and are not flagged; a plain remote
`$name` is left alone too (the sheets expand `$R`-style names locally).
Variables expanded locally are linted where they are fixed: the session's
NG and the sheet's W are plain assignments, so their values are linted as
remote text (VALUES below). ARM and RST are NOT linted: they are the output
of sh/p10-argv.py at run time, which admits only tokens of
[A-Za-z0-9_./:=-] (csh-safe by construction).

In a .md file only ```bash blocks are read; any other file is read whole
as bash. Lines starting with # and the bodies of local here documents are
skipped. A line that names an f3-family command but cannot be parsed is a
finding too. Moved from the zq3-r29 fill's private scratch/f3-csh-lint.py;
docs/lab/Run-sheet-passes.md says where the fill runs it.

Usage: f3-csh-lint.py FILE...   Exit 1 and one line per finding
"FILE:LINE: problem: remote string" if any; 0 if clean; 2 on usage.
"""
import re
import sys

USAGE = "Usage: f3-csh-lint.py FILE..."
COMMANDS = {"f3", "tf3", "f3m", "f3o", "f3a"}
# Words of a wrapper call that are the wrapper's own, not sent to f3.
OWN_WORDS = {"tf3": 2}
OPERATORS = ("&&", "||", "|", ";", "(", ")", "&")
BAD = [
    (re.compile(r"(?<![\w$])\d+>"), "digit before > (csh reads it as an argument)"),
    (re.compile(r"\$\("), "$(…) command substitution"),
    (re.compile(r"<<"), "<< here document"),
    (re.compile(r"(^|[;&|]\s*|\s)(then|fi|do|done|esac)(\s|;|$)"), "sh control flow"),
    (re.compile(r"(^|[;&|]\s*)[A-Za-z_][A-Za-z0-9_]*=\S*\s+\S"), "VAR=value prefix (use env)"),
    (re.compile(r"(^|[;&|]\s*)export(\s|$)"), "export (csh has setenv)"),
    (re.compile(r"(^|[;&|]\s*)\{(\s|$)|(^|[;\s])\}(\s|;|$)"), "{ } grouping"),
    (re.compile(r">\|"), ">| (csh: > then a pipe)"),
    (re.compile(r"&>"), "&> (csh uses >&)"),
    (re.compile(r"\$\{[^}]*:-"), "${…:-…} default (csh: Bad : modifier)"),
]
# Checked on the whole remote string, quotes and sh -c bodies included.
HISTORY = [(re.compile(r"![^\s=]"), "! history substitution (csh: Event not found)")]
# Checked on each double-quoted sh -c body: tcsh expands these before sh runs it.
SH_DOUBLE = re.compile(r"\bsh -c \"([^\"]*)\"")
DOUBLE_BODY = [(re.compile(r"[$`]"), "$ or ` in sh -c \"…\" (tcsh expands it before sh)")]
# Checked on the remote text without its own quoted parts: tcsh globs only unquoted words.
UNQUOTED = [(re.compile(r"[*?\[]"), "unquoted glob (csh: No match aborts)")]
# Locally expanded variables whose fixed values are remote text (see the docstring).
VALUES = ("NG", "W")
VARIABLE = re.compile(r"\$(\{[^}]*\}|[A-Za-z_][A-Za-z0-9_]*|[0-9?#@*!$-])")
REDIRECTION = re.compile(r"\d*(>>|>&|>|<)")


def skip_subst(s, i):
    """Index after a $(…) starting at s[i] == '$', with nested quotes and parentheses."""
    depth, i = 1, i + 2
    while i < len(s) and depth:
        c = s[i]
        if c == "'":
            i = s.index("'", i + 1)
        elif c == '"':
            i = skip_double(s, i)
            continue
        elif c == "(":
            depth += 1
        elif c == ")":
            depth -= 1
        i += 1
    return i


def skip_double(s, i):
    """Index after a double-quoted string starting at s[i] == '"'."""
    i += 1
    while s[i] != '"':
        if s[i] == "\\":
            i += 1
        elif s.startswith("$(", i):
            i = skip_subst(s, i)
            continue
        i += 1
    return i + 1


def expansion(s, i):
    """(remote text, next index) for a bash expansion at s[i]: $(…), $VAR or `…` become X."""
    if s.startswith("$(", i):
        return "X", skip_subst(s, i)
    if s[i] == "`":
        return "X", s.index("`", i + 1) + 1
    m = VARIABLE.match(s, i)
    return ("X", m.end()) if m else ("$", i + 1)


def word(line, i):
    """(remote text, next index) of the bash word starting at line[i]."""
    text, n = "", len(line)
    while i < n and line[i] not in " \t" and not any(line.startswith(o, i) for o in OPERATORS):
        c = line[i]
        if c == "'":
            j = line.index("'", i + 1)
            text += line[i + 1:j]
            i = j + 1
        elif c == '"':
            j = skip_double(line, i)
            text += local(line[i + 1:j - 1])
            i = j
        elif c == "\\" and i + 1 < n:
            text += line[i + 1]
            i += 2
        elif c in "$`":
            part, i = expansion(line, i)
            text += part
        else:
            text += c
            i += 1
    return text, i


def tokens(line):
    """Bash words as (kind, remote_text): kind 'op', 'redir' or 'word'; a comment ends the line."""
    out, i, n = [], 0, len(line)
    while i < n:
        c = line[i]
        if c in " \t":
            i += 1
            continue
        if c == "#":
            break
        op = next((o for o in OPERATORS if line.startswith(o, i)), None)
        if op:
            out.append(("op", op))
            i += len(op)
            continue
        m = REDIRECTION.match(line, i)
        if m and (not out or out[-1][0] != "word" or line[i - 1] in " \t"):
            out.append(("redir", m.group(0)))
            i = m.end()
            continue
        text, i = word(line, i)
        out.append(("word", text))
    return out


def local(inner):
    """Double-quoted text after bash's own expansions: each one becomes X."""
    s, i, out = inner, 0, ""
    while i < len(s):
        if s[i] in "$`":
            part, i = expansion(s, i)
            out += part
        elif s[i] == "\\" and i + 1 < len(s) and s[i + 1] in '$`"\\':
            out += s[i + 1]
            i += 2
        else:
            out += s[i]
            i += 1
    return out


def remote_strings(line):
    """Each string an f3-family command in this bash line sends to tcsh."""
    toks, found, i = tokens(line), [], 0
    while i < len(toks):
        kind, text = toks[i]
        # Any bare f3-family word starts a call: at a command start, or as
        # the command a wrapper runs (rcsave NAME f3 …, timeout N f3 …).
        if kind == "word" and text in COMMANDS:
            words, i = [], i + 1
            while i < len(toks) and toks[i][0] == "word":
                words.append(toks[i][1])
                i += 1
            found.append(" ".join(words[OWN_WORDS.get(text, 0):]))
            continue
        i += 1
    return found


def unquoted(remote):
    """The remote text without its own '…' and "…" parts (tcsh does not glob inside them)."""
    return re.sub(r"'[^']*'|\"[^\"]*\"", "Q", remote)


def strip_sh_bodies(remote):
    """Drop `sh -c '…'` and `sh -c "…"` bodies for the BAD and UNQUOTED checks.

    A single-quoted body reaches sh untouched. A double-quoted one does not
    (tcsh expands $ and backquotes in it): problems() checks it with
    DOUBLE_BODY first; its other text is quoted for tcsh, so it is dropped here.
    """
    return re.sub(r"\bsh -c (?:'[^']*'|\"[^\"]*\")", "sh -c BODY", remote)


def problems(remote):
    """Why this remote string is csh-unsafe (empty if it is not)."""
    found = [why for pattern, why in HISTORY if pattern.search(remote)]
    for body in SH_DOUBLE.findall(remote):
        found += [why for pattern, why in DOUBLE_BODY if pattern.search(body) and why not in found]
    checked = strip_sh_bodies(remote)
    found += [why for pattern, why in BAD if pattern.search(checked)]
    return found + [why for pattern, why in UNQUOTED if pattern.search(unquoted(checked))]


def value_strings(line):
    """The values of NAME="…" assignments for NAME in VALUES, as tcsh will see them inside an f3 string."""
    m = re.match(r'\s*(%s)="((?:[^"\\]|\\.)*)"\s*(;|$|#)' % "|".join(VALUES), line)
    return [local(m.group(2))] if m else []


def code_lines(path, text):
    """(line number, logical bash line) of every code line: sheet bash blocks, or the whole file."""
    markdown = path.endswith(".md")
    inside, heredoc = not markdown, None
    logical, first = "", None
    for number, line in enumerate(text.splitlines(), 1):
        if markdown and line.startswith("```"):
            inside = line.startswith("```bash")
            continue
        if not inside:
            continue
        if heredoc:
            if line.strip() == heredoc:
                heredoc = None
            continue
        if first is None:
            first = number
        if line.endswith("\\"):
            logical += line[:-1] + " "
            continue
        logical += line
        # A local here document's body is data, not code; one sent to f3 is flagged as <<.
        m = re.search(r"<<-?\s*'?(\w+)'?", logical)
        if m and not re.search(r"\b(f3|tf3|f3m|f3o|f3a)\b[^|]*<<", logical):
            heredoc = m.group(1)
        yield first, logical
        logical, first = "", None


def lint(path):
    findings = []
    with open(path, encoding="utf-8") as stream:
        text = stream.read()
    for number, line in code_lines(path, text):
        if line.lstrip().startswith("#"):
            continue
        try:
            remotes = remote_strings(line)
        except (ValueError, IndexError):
            if re.search(r"(^|[;&|(]\s*)(%s)\s" % "|".join(sorted(COMMANDS)), line):
                findings.append("%s:%d: unparsed f3 line: %s" % (path, number, line.strip()))
            continue
        for remote in remotes + value_strings(line):
            for why in problems(remote):
                findings.append("%s:%d: %s: %s" % (path, number, why, remote))
    return findings


def main(argv):
    if len(argv) < 2:
        print(USAGE, file=sys.stderr)
        return 2
    findings = [f for path in argv[1:] for f in lint(path)]
    for finding in findings:
        print(finding)
    return 1 if findings else 0


if __name__ == "__main__":
    sys.exit(main(sys.argv))
