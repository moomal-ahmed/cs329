#!/usr/bin/env python3
"""Step 4: mine real cleanup-bug fixes (buggy/fixed commit pairs) from merged GitHub pull requests.

Population: merged pull requests in Go repositories, merged 2022-01-01..2026-11-28, whose title
matches one of the fixed phrases below. Eligibility for a sampled PR:
  B1 the repository has >= 200 stars and a permissive license
  B2 the fix touches 1..5 non-test .go files and changes <= 200 lines (a focused fix)
Sampling: candidates are shuffled with seed 329 and walked in order until each group has QUOTA
eligible pairs. Every pair is a CANDIDATE: two people must confirm from the diff that it fixes a
real cleanup bug (label sheet: bugfix_labels.csv) before it enters the benchmark.
buggy = first parent of the merge commit, fixed = the merge commit.
Output: bugfix_candidates.json, bugfix_pairs.json, bugfix_labels.csv
"""
import csv, json, random, subprocess, time
from pathlib import Path

HERE = Path(__file__).resolve().parent
SEED, QUOTA = 329, 40
LICENSES = {'MIT', 'Apache-2.0', 'BSD-2-Clause', 'BSD-3-Clause', 'ISC', 'MPL-2.0'}
BASE = 'is:pr is:merged language:Go merged:2022-01-01..2026-11-28'
QUERIES = {
    'file': ['"fd leak" in:title', '"file descriptor leak" in:title', '"file handle leak" in:title',
             '"unclosed file" in:title', '"close file" in:title', '"close the file" in:title',
             '"file leak" in:title', '"leaking file" in:title'],
    'db': ['"rows.Close" in:title', '"close rows" in:title', '"rows leak" in:title', '"connection leak" in:title',
           '"transaction leak" in:title', '"missing rollback" in:title', '"rollback" leak in:title',
           '"stmt leak" in:title', '"statement leak" in:title', '"tx leak" in:title'],
    'lock': ['"missing unlock" in:title', '"forgot to unlock" in:title', '"unlock" leak in:title',
             '"deadlock" fix in:title', '"data race" fix in:title', '"double lock" in:title'],
}


def gh(args, search=False):
    for attempt in range(6):
        r = subprocess.run(['gh', 'api', '-X', 'GET'] + args, capture_output=True, text=True)
        if r.returncode == 0:
            if search:
                time.sleep(2.1)
            return json.loads(r.stdout)
        if 'Not Found' in r.stderr or '422' in r.stderr:
            return None
        time.sleep(20 * (attempt + 1))
    return None


def candidates():
    out = {}
    for group, qs in QUERIES.items():
        for q in qs:
            for page in range(1, 11):
                res = gh(['search/issues', '-f', f'q={BASE} {q}', '-f', 'per_page=100', '-f', f'page={page}'], search=True)
                if not res or not res['items']:
                    break
                for it in res['items']:
                    repo = it['repository_url'].split('/repos/')[1]
                    key = f"{repo}#{it['number']}"
                    out.setdefault(key, {'repo': repo, 'number': it['number'], 'title': it['title'],
                                         'url': it['html_url'], 'closed': it['closed_at'][:10],
                                         'group': group, 'query': q})
                if len(res['items']) < 100:
                    break
            print(group, q, len(out), flush=True)
    return sorted(out.values(), key=lambda x: (x['group'], x['repo'], x['number']))


def main():
    cf = HERE / 'bugfix_candidates.json'
    cands = json.loads(cf.read_text()) if cf.exists() else candidates()
    cf.write_text(json.dumps(cands, indent=1))
    repo_info, pairs, rejected = {}, [], []
    order = random.Random(SEED).sample(cands, len(cands))
    have = {g: 0 for g in QUERIES}
    per_repo = {}
    for c in order:
        g = c['group']
        if have[g] >= QUOTA or per_repo.get((g, c['repo']), 0) >= 3:  # at most 3 pairs per repo per group
            continue
        if c['repo'] not in repo_info:
            ri = gh([f"repos/{c['repo']}"]) or {}
            repo_info[c['repo']] = {'stars': ri.get('stargazers_count', 0),
                                    'license': (ri.get('license') or {}).get('spdx_id')}
        ri = repo_info[c['repo']]
        if ri['stars'] < 200 or ri['license'] not in LICENSES:
            rejected.append({**c, 'reason': f"B1 stars {ri['stars']} license {ri['license']}"})
            continue
        pr = gh([f"repos/{c['repo']}/pulls/{c['number']}"])
        files = gh([f"repos/{c['repo']}/pulls/{c['number']}/files", '-f', 'per_page=100']) or []
        if not pr or not pr.get('merge_commit_sha'):
            rejected.append({**c, 'reason': 'no merge commit'})
            continue
        go_files = [f for f in files if f['filename'].endswith('.go') and not f['filename'].endswith('_test.go')]
        changed = sum(f['additions'] + f['deletions'] for f in go_files)
        if not 1 <= len(go_files) <= 5 or changed > 200:
            rejected.append({**c, 'reason': f'B2 {len(go_files)} non-test .go files, {changed} lines'})
            continue
        commit = gh([f"repos/{c['repo']}/commits/{pr['merge_commit_sha']}"]) or {}
        parents = [p['sha'] for p in commit.get('parents', [])]
        pairs.append({**c, 'stars': ri['stars'], 'license': ri['license'], 'merged': (pr.get('merged_at') or '')[:10],
                      'fixed_commit': pr['merge_commit_sha'], 'buggy_commit': parents[0] if parents else None,
                      'files': [f['filename'] for f in go_files], 'changed_lines': changed,
                      'post_cutoff': (pr.get('merged_at') or '') >= '2026-07-01',
                      'split': 'dev' if len([p for p in pairs if p['group'] == g]) % 5 == 4 else 'test',
                      'label': 'CANDIDATE: needs two independent labelers'})
        have[g] += 1
        per_repo[(g, c['repo'])] = per_repo.get((g, c['repo']), 0) + 1
        print(g, have[g], c['repo'], c['number'], c['title'][:70], flush=True)
        if all(v >= QUOTA for v in have.values()):
            break
    (HERE / 'bugfix_pairs.json').write_text(json.dumps({'seed': SEED, 'quota': QUOTA, 'pairs': pairs,
                                                         'rejected_while_sampling': rejected}, indent=1))
    with open(HERE / 'bugfix_labels.csv', 'w', newline='') as fh:
        w = csv.writer(fh)
        w.writerow(['group', 'split', 'url', 'title', 'buggy_commit', 'fixed_commit',
                    'labeler1_real_cleanup_bug(y/n)', 'labeler1_kind', 'labeler2_real_cleanup_bug(y/n)', 'labeler2_kind', 'notes'])
        for p in pairs:
            w.writerow([p['group'], p['split'], p['url'], p['title'], p['buggy_commit'], p['fixed_commit'], '', '', '', '', ''])
    print('pairs', have, 'rejected', len(rejected))


if __name__ == '__main__':
    main()
