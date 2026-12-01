#!/usr/bin/env python3
"""Score RescFlow on the real sample against the settled labels.

Usage: /usr/bin/python3 eval/score_real.py <tag> [--agreed-only]
Reads results/real/<tag>/functions.jsonl (eval/real_eval.py) and, if present, bugfix.jsonl
(eval/bugfix_eval.py); labels from sample/function_labels_settled.csv and bugfix_labels_settled.csv.
Writes results/real/<tag>/score.txt and score.json.

Function metrics, per split and group:
  coverage   - functions RescFlow analyzed (not NA)
  agreement  - RescFlow category == label, over analyzed functions
  missed     - label C, RescFlow A/B/X  (dangerous: a real problem gets no review)
  false alarm- label A/B, RescFlow C
  no-resource- label A/B/C, RescFlow X  (RescFlow did not see the resource or lock at all)
"""
import csv, json, sys
from collections import Counter, defaultdict
from pathlib import Path

sys.path.insert(0, str(Path(__file__).resolve().parent))
import real_eval as R


def main():
    tag = sys.argv[1]
    agreed_only = '--agreed-only' in sys.argv
    out = R.ROOT / 'results' / 'real' / tag
    labels = {r['url']: r for r in csv.DictReader(open(R.SAMPLE / 'function_labels_settled.csv'))}
    rows = [json.loads(l) for l in (out / 'functions.jsonl').read_text().splitlines()]
    lines, js = [], {'tag': tag, 'agreed_only': agreed_only, 'functions': {}, 'bugfix': {}}
    groups = defaultdict(list)
    for r in rows:
        lab = labels[r['url']]
        if agreed_only and lab['settled_by'] != 'agreement':
            continue
        r['label'] = lab['final']
        groups[(r['set'], r['group'])].append(r)
        groups[(r['set'], 'all')].append(r)
    lines.append(f"RescFlow on the real sample ({tag}){' - agreed labels only' if agreed_only else ''}")
    lines.append(f"{'set':<11}{'group':<6}{'n':>4}{'analyzed':>10}{'agree':>12}{'missed C':>10}{'false C':>9}{'no-res':>8}  confusion label->rescflow")
    for k in sorted(groups):
        g = groups[k]
        an = [r for r in g if r['rescflow'] != 'NA']
        ag = sum(r['rescflow'] == r['label'] for r in an)
        missed = sum(r['label'] == 'C' and r['rescflow'] in 'ABX' for r in an)
        labC = sum(r['label'] == 'C' for r in an)
        fa = sum(r['label'] in 'AB' and r['rescflow'] == 'C' for r in an)
        labAB = sum(r['label'] in 'AB' for r in an)
        nores = sum(r['label'] in 'ABC' and r['rescflow'] == 'X' for r in an)
        conf = Counter(f"{r['label']}->{r['rescflow']}" for r in an)
        lines.append(f"{k[0]:<11}{k[1]:<6}{len(g):>4}{len(an):>6} ({100*len(an)//max(len(g),1):>2}%)"
                     f"{ag:>5}/{len(an):<3}({100*ag//max(len(an),1):>2}%){missed:>5}/{labC:<4}{fa:>4}/{labAB:<4}{nores:>5}   "
                     + ' '.join(f'{c}:{n}' for c, n in sorted(conf.items())))
        js['functions'][f'{k[0]}|{k[1]}'] = dict(n=len(g), analyzed=len(an), agree=ag, missed=missed, label_C=labC,
                                                 false_alarm=fa, label_AB=labAB, no_resource=nores, confusion=dict(conf))
    na = Counter((r['why'][0] if r['why'] else '')[:90] for r in rows if r['rescflow'] == 'NA')
    lines.append('\nWhy functions were not analyzed (top reasons):')
    for w, n in na.most_common(12):
        lines.append(f'  {n:>4}  {w}')
    bf = out / 'bugfix.jsonl'
    if bf.exists():
        pr = [json.loads(l) for l in bf.read_text().splitlines()]
        lines.append('\nBug-fix pairs: RescFlow flags (category C on a changed function) at the buggy / fixed commit')
        for split in ('dev', 'test'):
            for bug in ('y', 'n'):
                s = [p for p in pr if p['split'] == split and p['final_bug'] == bug]
                an = [p for p in s if p['outcome'] != 'NA']
                fb = sum(p['outcome'] == 'flag' for p in an)
                ff = sum(bool(p.get('flag_fixed')) for p in an)
                fixed_clear = sum(p['outcome'] == 'flag' and p.get('flag_fixed') is False for p in an)
                name = 'real bugs' if bug == 'y' else 'not cleanup bugs'
                lines.append(f'  {split:<5}{name:<17} n={len(s):<3} analyzed={len(an):<3} flagged buggy={fb:<3} flagged fixed={ff:<3} flagged buggy & clear after fix={fixed_clear}')
                js['bugfix'][f'{split}|{bug}'] = dict(n=len(s), analyzed=len(an), flag_buggy=fb, flag_fixed=ff, caught_and_cleared=fixed_clear)
    (out / ('score_agreed.txt' if agreed_only else 'score.txt')).write_text('\n'.join(lines) + '\n')
    (out / ('score_agreed.json' if agreed_only else 'score.json')).write_text(json.dumps(js, indent=1))
    print('\n'.join(lines))


if __name__ == '__main__':
    main()
