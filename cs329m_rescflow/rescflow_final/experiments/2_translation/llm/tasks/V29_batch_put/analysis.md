# RescFlow analysis of V29_batch_put

- struct `Batch` (mutex): category A, plan MUTEX_INNER
  - fact: field b: unguarded-read (0/2 accesses hold , 0 writes)
  - fact: field bm: unguarded-read (0/3 accesses hold , 0 writes)
  - fact: field earlyErrors: guarded (9/9 accesses hold m, 4 writes)
- struct `dsBatch` (mutex): category A, plan MUTEX_INNER
  - fact: field puts: guarded (4/4 accesses hold m, 2 writes)
