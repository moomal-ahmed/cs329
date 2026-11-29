# RescFlow analysis of S18_rwmutex_config_readers

- struct `Config` (mutex): category A, plan MUTEX_INNER
  - fact: field tags: guarded (3/3 accesses hold mu, 1 writes)
  - fact: field version: guarded (3/3 accesses hold mu, 1 writes)
