#!/usr/bin/env python3
"""Extracts the type of every `let vNN` binding of display.rs from rustc's
-Zunpretty=hir,typed (Display style, trimmed paths) and -Zunpretty=mir
(local declarations: no trimmed paths) dumps.

usage: display_extract.py display.hir display.mir > display.golden
Output lines: `vNN<TAB>hir-type<TAB>mir-type`."""
import re, sys

def top_level_as(s):
    # s = "(INNER as TYPE)"; TYPE is one pretty-printer word, so the split
    # point is the last " as " that is at nesting depth 0 when scanning the
    # text after it.
    s = s.strip()
    assert s.startswith('(') and s.endswith(')'), s
    body = s[1:-1]
    i = len(body)
    while True:
        i = body.rfind(' as ', 0, i)
        assert i >= 0, s
        tail = body[i + 4:]
        d = 0
        ok = True
        j = 0
        while j < len(tail):
            c = tail[j]
            if tail.startswith('->', j):
                j += 2
                continue
            if c in '<([{':
                d += 1
            elif c in '>)]}':
                d -= 1
                if d < 0:
                    ok = False
                    break
            j += 1
        if ok and d == 0:
            return tail

hir = ' '.join(open(sys.argv[1]).read().split())
types = {}
def last_paren_group(s):
    # The bound value is printed as `(... as T)`: take the parenthesized
    # group that ends the statement.
    assert s.endswith(')'), s
    d = 0
    for i in range(len(s) - 1, -1, -1):
        if s[i] == ')':
            d += 1
        elif s[i] == '(':
            d -= 1
            if d == 0:
                return s[i:]
    raise ValueError(s)

for m in re.finditer(r'let (v\d\d)\b(.*?);(?= let | \} )', hir):
    types[m.group(1)] = [top_level_as(last_paren_group(m.group(2)))]

mir = open(sys.argv[2]).read()
# Bodies are separated by a closing brace at column 0.
for body in re.split(r'\n\}\n', mir):
    locs = dict(re.findall(r'let (?:mut )?(_\d+): (.*);', body))
    for name, loc in re.findall(r'debug (v\d\d) => (.*);', body):
        if name not in types or len(types[name]) != 1:
            continue
        if loc in locs:
            types[name].append(locs[loc])
        elif loc.startswith('const ZeroSized: '):
            types[name].append(loc[len('const ZeroSized: '):])
for k in sorted(types):
    print('\t'.join(types[k] + [''] * (2 - len(types[k])) if False else [k] + types[k] + [''] * (2 - len(types[k]))))
