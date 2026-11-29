# RescFlow analysis of S17_counter_and_log

- struct `Tracker` (mutex): category A, plan MUTEX_INNER
  - fact: field hits: guarded (3/3 accesses hold mu, 1 writes)
  - fact: field seen: guarded (3/3 accesses hold mu, 1 writes)
