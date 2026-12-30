"""Writes cases.tsv from gen.py's cases.json and the expected.txt of the
faulty projects: the verdict of a case is the codes found inside its _bad
function. Run from the repository root, after gen.py, blaise fmt and
go test ./internal/check -run TestCheckUnproven/juliet -update."""
import json
import os
import re

HERE = os.path.dirname(__file__)
cases = json.load(open(os.path.join(HERE, 'cases.json')))
diags = {}
for proj in sorted({c['proj'] for c in cases}):
    for l in open('internal/testdata/unproven/%s/expected.txt' % proj):
        m = re.match(r'src/(\w+)\.blz:(\d+):\d+: (\w+) ', l)
        diags.setdefault((proj, m.group(1)), []).append((int(m.group(2)), m.group(3)))
rows = ['case\tclass\tcwe\tjuliet_file\tverdict\tfaulty\thealthy\tnote']
for c in cases:
    healthy = 'run/%s/src/%s.blz' % (c['proj'], c['run_module'])
    if c['where'] == 'run':
        verdict, faulty = 'run', healthy
    else:
        faulty = 'unproven/%s/src/%s.blz' % (c['proj'], c['unproven_module'])
        lines = open('testdata/' + faulty).read().split('\n')
        start = next(i for i, l in enumerate(lines) if l.startswith('fn %s_bad(' % c['name'])) + 1
        end = next((i for i in range(start, len(lines)) if lines[i].startswith('// Juliet:')), len(lines))
        codes = sorted({d[1] for d in diags.get((c['proj'], c['unproven_module']), []) if start <= d[0] <= end})
        assert codes, c['name']
        verdict = '+'.join(codes)
    rows.append('\t'.join([c['name'], c['klass'], 'CWE-%d' % c['cwe'], c['file'], verdict, faulty, healthy, c['note']]))
open(os.path.join(HERE, '..', 'cases.tsv'), 'w').write('\n'.join(rows) + '\n')
