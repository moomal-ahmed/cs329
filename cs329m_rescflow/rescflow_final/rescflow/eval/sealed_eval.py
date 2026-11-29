#!/usr/bin/env python3
"""Final evaluation on the sealed set testdata/sealed_v2 (written by an independent agent).

Usage: /usr/bin/python3 eval/sealed_eval.py <rescflow binary>

1. Verifies the seal (SHA-256 of every file listed in SEAL.txt) and records the unseal time.
2. Runs the frozen analyzer: per program category vs labels.json expected_category, confusion
   matrix, and for every program the decision with its facts/review reasons.
3. Runs the differential test (eval/differential.py with --os --db) on the generated programs.
4. Writes guided-LLM inputs (analysis.md per program) to results/v2/sealed_inputs/ for the
   analysis-guided translation condition.
Results: results/v2/sealed_eval.{json,txt}.
"""
import hashlib, json, subprocess, sys, time
from collections import Counter
from pathlib import Path

ROOT = Path(__file__).resolve().parents[1]
SET = ROOT / 'testdata' / 'sealed_v2'


def main():
    binary = str(Path(sys.argv[1]).resolve())
    tag = next((a.split('=', 1)[1] for a in sys.argv if a.startswith('--tag=')), '')
    out = ROOT / 'results' / 'v2'
    out.mkdir(parents=True, exist_ok=True)
    # 1. seal
    seal = (SET / 'SEAL.txt').read_text()
    checked, bad = 0, []
    for line in seal.splitlines():
        parts = line.split()
        if len(parts) >= 2 and len(parts[0]) == 64 and all(c in '0123456789abcdef' for c in parts[0]):
            rel = parts[-1]
            f = (SET / rel) if (SET / rel).exists() else (ROOT / rel)
            if not f.exists():
                f = next(SET.rglob(Path(rel).name), None)
            if f is None or hashlib.sha256(f.read_bytes()).hexdigest() != parts[0]:
                bad.append(rel)
            checked += 1
    unseal = time.strftime('%Y-%m-%d %H:%M:%S %Z')
    if not tag:
        (out / 'sealed_unseal_time.txt').write_text(f'unsealed {unseal}; seal entries checked {checked}, mismatches {bad}\n')
    # 2. analysis
    labels = {x['id']: x for x in json.loads((SET / 'labels.json').read_text())}
    rep = json.loads(subprocess.run([binary, '-format', 'json', './testdata/sealed_v2/...'], cwd=ROOT,
                                    capture_output=True, text=True).stdout)
    pd = {p['package']: p for p in rep['program_decisions']}
    rows, conf = [], Counter()
    for lid, lab in sorted(labels.items()):
        name = Path(lab['file']).parent.name if lab.get('file') else f"{lid}_{lab['name']}"
        got = pd.get(name, {}).get('category', 'A')  # no resource and no lock: nothing to review
        exp = lab['expected_category']
        conf[(exp, got)] += 1
        decs = [d for d in rep['decisions'] if d['func'].split('.')[0] == name]
        locks = [l for l in (rep.get('locks') or []) if l['package'].endswith('/' + name)]
        rows.append({'id': lid, 'program': name, 'group': lab.get('group'), 'expected': exp, 'decided': got,
                     'agree': exp == got, 'resources': pd.get(name, {}).get('resources', []),
                     'decisions': [{k: d.get(k) or ([] if k in ('review', 'facts') else d.get(k)) for k in ('var', 'category', 'plan', 'review', 'facts')} for d in decs],
                     'locks': [{k: l.get(k) or [] if k in ('review', 'facts') else l.get(k) for k in ('type', 'category', 'plan', 'review', 'facts')} for l in locks],
                     'label_justification': lab.get('justification') or lab.get('expected_category_justification', '')})
    agree = sum(r['agree'] for r in rows)
    bygroup = {}
    for r in rows:
        g = bygroup.setdefault(r['group'], [0, 0])
        g[0] += r['agree']
        g[1] += 1
    # conservative vs unsafe errors: deciding C (or B) where A expected is conservative;
    # deciding A where C expected is the dangerous direction (no review for a real conflict)
    rank = {'A': 0, 'B': 1, 'C': 2}
    conservative = sum(n for (e, g), n in conf.items() if rank[g] > rank[e])
    unsafe = sum(n for (e, g), n in conf.items() if rank[g] < rank[e])
    # 3. differential
    d = subprocess.run(['/usr/bin/python3', str(ROOT / 'eval' / 'differential.py'), binary, './testdata/sealed_v2/...',
                        str(out), '--os', '--db', f'--name=sealed_differential{tag}', f'--input={SET / "input.txt"}'],
                       cwd=ROOT, capture_output=True, text=True)
    diff = json.loads((out / f'sealed_differential{tag}.json').read_text())['summary'] if (out / f'sealed_differential{tag}.json').exists() else {'error': d.stderr[-2000:]}
    # 4. guided inputs
    gi = out / ('sealed_inputs' + tag)
    gi.mkdir(exist_ok=True)
    for r in rows:
        md = [f"# RescFlow analysis of {r['program']}", '']
        for dd in r['decisions']:
            md.append(f"- resource `{dd['var']}`: category {dd['category']}, plan {dd['plan']}")
            md += [f"  - fact: {f}" for f in dd.get('facts', [])]
            md += [f"  - REVIEW: {x}" for x in dd.get('review', []) or []]
        for l in r['locks']:
            md.append(f"- struct `{l['type']}` (mutex): category {l['category']}, plan {l['plan']}")
            md += [f"  - fact: {f}" for f in l.get('facts', [])]
            md += [f"  - REVIEW: {x}" for x in l.get('review', []) or []]
        if not r['decisions'] and not r['locks']:
            md.append('- no resources or mutexes found')
        (gi / f"{r['program']}.md").write_text('\n'.join(md) + '\n')
    summary = {'unsealed': unseal, 'seal_checked': checked, 'seal_mismatches': bad, 'programs': len(rows),
               'categories_agree': agree, 'by_group': bygroup,
               'confusion': {f'{e}->{g}': n for (e, g), n in sorted(conf.items())},
               'conservative_errors': conservative, 'unsafe_errors': unsafe, 'differential': diff}
    (out / f'sealed_eval{tag}.json').write_text(json.dumps({'summary': summary, 'rows': rows}, indent=1))
    lines = [f"Sealed set v2 (independently written, {len(rows)} programs): {summary}"]
    for r in rows:
        lines.append(f"  {r['program']:36s} {r['group']:5s} expected {r['expected']} decided {r['decided']} {'ok' if r['agree'] else 'MISMATCH'}  {r['resources']}")
        if not r['agree']:
            for dd in r['decisions']:
                lines.append(f"      {dd['var']}: {dd['category']} {dd['plan']} review={dd.get('review')}")
            for l in r['locks']:
                lines.append(f"      lock {l['type']}: {l['category']} {l['plan']} review={l.get('review')} facts={l['facts']}")
            lines.append(f"      label: {r['label_justification'][:400]}")
    (out / f'sealed_eval{tag}.txt').write_text('\n'.join(lines) + '\n')
    print('\n'.join(lines))


if __name__ == '__main__':
    main()
