# RescFlow analysis of V22_dir_info_cache_store

- struct `DirInfoCache` (mutex): category A, plan MUTEX_INNER
  - fact: field dirs: guarded (3/3 accesses hold mu, 0 writes)
  - fact: field listeners: guarded (3/3 accesses hold mu, 0 writes)
