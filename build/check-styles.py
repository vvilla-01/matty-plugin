#!/usr/bin/env python3
"""Fail if styles.ts declares the same rule twice.

The stylesheets are template literals, so an edit that appends instead of
replacing leaves two rules for the same selector and the later one silently
wins. That has produced two shipped visual bugs, both of which looked like the
edit simply had no effect.

Three things this used to miss, and no longer does:

  * The head pattern required a rule to start with . # : or [, so every rule
    headed by an element name was invisible — including all four
    `button.vntv-pill` rules, exactly the kind a later duplicate would break.
  * It sliced from the first literal to the LAST backtick-semicolon in the
    file, swallowing the code between the two stylesheets as if it were CSS.
    Each literal is now found and scanned on its own.
  * A comma-separated head only registered its final line.

What counts as a duplicate is deliberately narrow, because `.vntv` legitimately
appears both in the box-sizing reset list and as its own rule, and those do not
fight: two rules declaring DIFFERENT properties for overlapping selectors is
ordinary CSS. The accident worth catching is a rule repeated in the same shape —
the same lone selector twice, or the same list twice — which is what an
append-instead-of-replace produces.
"""
import collections
import glob
import re
import sys

path = 'webapp/src/styles.ts'
source = open(path).read()

literals = re.findall(r'^const [A-Z_]+ = `(.*?)^`;', source, re.S | re.M)
if not literals:
    print(f'{path}: found no stylesheet literals to check', file=sys.stderr)
    sys.exit(1)

# Braces first, because nothing below is meaningful on a stylesheet the browser
# will refuse to finish reading. A splice that leaves ".vntv-x {.vntv-x {" is a
# syntax error, and a browser does not recover from one: it discards every rule
# after it and reports nothing. That shipped once, silently, and took a third of
# the stylesheet with it.
# A ${...} interpolation is TypeScript, not CSS: its braces are not a rule
# opening. They used to be counted as one, which only worked because no line had
# held two interpolations — the motion timings are the first that do.
def uninterpolated(css):
    return re.sub(r'\$\{[^}]*\}', 'X', css)


for index, css in enumerate(literals):
    plain = uninterpolated(re.sub(r'/\*.*?\*/', '', css, flags=re.S))
    opens, closes = plain.count('{'), plain.count('}')
    if opens != closes:
        print(f'{path}: stylesheet {index + 1} has {opens} opening braces and {closes} closing ones',
              file=sys.stderr)
        sys.exit(1)

    for number, line in enumerate(plain.split('\n'), 1):
        if line.count('{') > 1:
            print(f'{path}: line {number} opens two rules at once: {line.strip()[:70]}', file=sys.stderr)
            sys.exit(1)

heads = []
for css in literals:
    # Unindented heads only, so rules nested in @media/@container/@supports are
    # left alone. Comments are stripped first so a brace inside one cannot end
    # a head early.
    plain = uninterpolated(re.sub(r'/\*.*?\*/', '', css, flags=re.S))
    for head in re.findall(r'(?m)^([A-Za-z.#:\[][^{]*?)\{', plain):
        parts = [' '.join(p.split()) for p in head.split(',')]
        parts = [p for p in parts if p]
        if parts:
            heads.append(tuple(parts))

# A selector with :has() must end in a class or an id. Where its last part is a
# bare element (`> div:empty`) or `*`, the browser cannot tell from a change
# which of those the rule could be about, so it works out the style of every
# one of them in the whole of Mattermost again, with each letter typed
# anywhere: 1,300 elements a letter in a channel of 30 messages, for one rule
# that ends in a div. One that ends in a class costs nothing that can be
# measured. Inside @media and @container as well, so not from heads above.
def outside_brackets(selector):
    kept, depth = '', 0
    for letter in selector:
        if letter in '([':
            depth += 1
        elif letter in ')]':
            depth -= 1
        elif depth == 0:
            kept += letter
    return kept


def selectors_of(head):
    parts, depth = [''], 0
    for letter in head:
        if letter in '([':
            depth += 1
        elif letter in ')]':
            depth -= 1
        if letter == ',' and depth == 0:
            parts.append('')
        else:
            parts[-1] += letter
    return [' '.join(part.split()) for part in parts]


bare = []
for css in literals:
    plain = uninterpolated(re.sub(r'/\*.*?\*/', '', css, flags=re.S))
    for head in re.findall(r'([^{};]+)\{', plain):
        if head.strip().startswith('@'):
            continue
        for selector in selectors_of(head):
            last = re.split(r'[\s>+~]+', outside_brackets(selector).strip())[-1]
            if ':has(' in selector and '.' not in last and '#' not in last:
                bare.append(selector)

if bare:
    print(f'{path}: :has() in a selector that does not end in a class or an id, so every letter typed is slow:',
          file=sys.stderr)
    for selector in bare:
        print(f'  {selector}', file=sys.stderr)
    sys.exit(1)

# The dots that move for as long as somebody is live, with the panel open beside
# the chat all evening: in steps, so that the browser draws a few pictures a
# second for them and not one for each of the screen's, and by nothing but what
# it can move without working out styles and painting again.
LIVE_DOTS = ('.vntv-live-pulse', '.vntv-upnext-dot', '.vntv-bar-clips[data-state="live"] .vntv-bar-dot::after')
whole = '\n'.join(re.sub(r'/\*.*?\*/', '', css, flags=re.S) for css in literals)
for selector in LIVE_DOTS:
    rule = re.search(r'(?m)^' + re.escape(selector) + r' \{([^}]*)\}', whole)
    moved = re.search(r'animation: ([a-z-]+) [\d.]+s steps\(\d+\) infinite;', rule.group(1)) if rule else None
    frames = re.search(r'(?m)^@keyframes ' + moved.group(1) + r' \{\n(.*?)^\}', whole, re.S) if moved else None
    if not frames or set(re.findall(r'([a-z-]+):', frames.group(1))) - {'opacity', 'transform', 'filter'}:
        print(f'{path}: {selector} moves all evening: in steps(), and only by opacity, transform or filter',
              file=sys.stderr)
        sys.exit(1)

counts = collections.Counter(heads)
duplicates = {h: n for h, n in counts.items() if n > 1}

if duplicates:
    print(f'{path}: duplicate rules, the later one silently wins:', file=sys.stderr)
    for head, count in sorted(duplicates.items()):
        print(f'  {", ".join(head)}  x{count}', file=sys.stderr)
    sys.exit(1)

# And the other direction: a class the components ask for that no rule defines.
#
# Editing this file by slicing between two landmarks is how it is maintained,
# and one such slice silently took the whole "Up next" block with the section it
# was aiming at. Everything still compiled, every check still passed, and the
# panel rendered as an unstyled bulleted list.
components = set()
for source_file in glob.glob('webapp/src/**/*.tsx', recursive=True):
    for name in re.findall(r'vntv-[a-z0-9-]+', open(source_file).read()):
        components.add(name)

styled = set()
for css in literals:
    for name in re.findall(r'vntv-[a-z0-9-]+', css):
        styled.add(name)

undressed = sorted(components - styled)
if undressed:
    print(f'{path}: classes used by a component with no rule anywhere:', file=sys.stderr)
    for name in undressed:
        print(f'  .{name}', file=sys.stderr)
    sys.exit(1)

selectors = sum(len(h) for h in heads)
print(f'{path}: {len(literals)} stylesheets, {len(heads)} rules, {selectors} selectors, '
      f'{len(components)} classes used, none undressed')
