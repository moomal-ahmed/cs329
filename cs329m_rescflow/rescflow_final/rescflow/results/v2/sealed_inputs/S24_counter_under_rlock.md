# RescFlow analysis of S24_counter_under_rlock

- struct `Cache` (mutex): category C, plan REVIEW
  - fact: field hits: inconsistent (2/3 accesses hold mu, 1 writes)
  - fact: field keys: guarded (3/3 accesses hold mu, 1 writes)
  - fact: field misses: inconsistent (2/3 accesses hold mu, 1 writes)
  - fact: field vals: guarded (3/3 accesses hold mu, 1 writes)
  - REVIEW: field hits is accessed under mu on 2 of 3 accesses but not at testdata/sealed_v2/S24_counter_under_rlock/main.go:68 read in S24_counter_under_rlock.scenario: data race, or a deliberate unsynchronized access?
  - REVIEW: field misses is accessed under mu on 2 of 3 accesses but not at testdata/sealed_v2/S24_counter_under_rlock/main.go:68 read in S24_counter_under_rlock.scenario: data race, or a deliberate unsynchronized access?
