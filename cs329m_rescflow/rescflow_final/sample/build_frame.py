#!/usr/bin/env python3
"""Step 1: enumerate the sampling frame from the GitHub search API.

Population (fixed before any tool run):
  main frame : language:Go, >=200 stars, pushed in the 12 months before 2026-11-28,
               not archived, not a fork, permissive license (MIT, Apache-2.0, BSD-2/3, ISC, MPL-2.0)
  fresh frame: same, but created on/after 2026-07-01 and >=50 stars (post LLM-cutoff code)

The search API returns at most 1000 hits per query, so star ranges are split until each
range holds < 1000 repos. Output: frame_main.json, frame_fresh.json (one record per repo).
Usage: /usr/bin/python3 build_frame.py
"""
import json, subprocess, time
from pathlib import Path

HERE = Path(__file__).resolve().parent
BASE = 'language:Go pushed:>=2025-11-28 archived:false fork:false'
LICENSES = {'MIT', 'Apache-2.0', 'BSD-2-Clause', 'BSD-3-Clause', 'ISC', 'MPL-2.0'}


def search(q, page):
    for attempt in range(6):
        r = subprocess.run(['gh', 'api', '-X', 'GET', 'search/repositories', '-f', f'q={q}',
                            '-f', 'per_page=100', '-f', f'page={page}', '-f', 'sort=stars'],
                           capture_output=True, text=True)
        if r.returncode == 0:
            time.sleep(2.1)  # 30 search requests per minute
            return json.loads(r.stdout)
        time.sleep(20 * (attempt + 1))
    raise RuntimeError(r.stderr)


def count(q):
    return search(q, 1)['total_count']


def ranges(lo, hi, extra):
    """Split [lo, hi] stars into ranges with < 1000 hits each."""
    q = f'{BASE} {extra} stars:{lo}..{hi}'
    n = count(q)
    if n < 1000 or lo == hi:
        return [(lo, hi, n)]
    mid = (lo + hi) // 2
    return ranges(lo, mid, extra) + ranges(mid + 1, hi, extra)


def collect(lo, extra, name):
    out = {}
    parts = ranges(lo, 1_000_000, extra)
    for a, b, n in parts:
        q = f'{BASE} {extra} stars:{a}..{b}'
        for page in range(1, min(10, (n + 99) // 100) + 1):
            for it in search(q, page)['items']:
                lic = (it.get('license') or {}).get('spdx_id')
                out[it['full_name']] = {'repo': it['full_name'], 'stars': it['stargazers_count'],
                                        'created': it['created_at'][:10], 'pushed': it['pushed_at'][:10],
                                        'license': lic, 'default_branch': it['default_branch'],
                                        'size_kb': it['size'], 'topics': it.get('topics', []),
                                        'description': (it.get('description') or '')[:200]}
        print(name, a, b, n, 'collected', len(out), flush=True)
    recs = sorted((r for r in out.values() if r['license'] in LICENSES), key=lambda r: r['repo'].lower())
    (HERE / f'frame_{name}.json').write_text(json.dumps({'query': f'{BASE} {extra} stars:>={lo}',
                                                         'licenses': sorted(LICENSES),
                                                         'retrieved': time.strftime('%Y-%m-%d %H:%M %Z'),
                                                         'hits_before_license_filter': len(out),
                                                         'repos': recs}, indent=1))
    print(name, 'frame size', len(recs), 'of', len(out))


if __name__ == '__main__':
    collect(50, 'created:>=2026-07-01', 'fresh')
    collect(200, '', 'main')
