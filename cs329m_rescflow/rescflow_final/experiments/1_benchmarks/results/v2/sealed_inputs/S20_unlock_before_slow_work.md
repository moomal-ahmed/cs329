# RescFlow analysis of S20_unlock_before_slow_work

- struct `Pool` (mutex): category C, plan REVIEW
  - fact: field done: guarded (3/3 accesses hold mu, 1 writes)
  - fact: field limit: inconsistent (1/2 accesses hold mu, 1 writes)
  - fact: field next: guarded (4/4 accesses hold mu, 1 writes)
  - fact: field sum: guarded (3/3 accesses hold mu, 1 writes)
  - REVIEW: field limit is accessed under mu on 1 of 2 accesses but not at testdata/sealed_v2/S20_unlock_before_slow_work/main.go:59 write in S20_unlock_before_slow_work.scenario: data race, or a deliberate unsynchronized access?
