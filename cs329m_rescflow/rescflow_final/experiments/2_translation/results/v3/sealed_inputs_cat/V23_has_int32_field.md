# RescFlow analysis of V23_has_int32_field

- struct `Accumulator` (mutex): category A, plan MUTEX_INNER
  - fact: field Metrics: guarded (4/4 accesses hold Mutex, 1 writes)
  - fact: field nMetrics: guarded (3/3 accesses hold Mutex, 1 writes)
