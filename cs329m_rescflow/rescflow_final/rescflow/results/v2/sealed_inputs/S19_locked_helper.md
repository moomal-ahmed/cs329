# RescFlow analysis of S19_locked_helper

- struct `Queue` (mutex): category B, plan MUTEX_INNER + LOCKED_HELPER
  - fact: field items: guarded (3/3 accesses hold mu, 1 writes)
  - fact: field total: guarded (3/3 accesses hold mu, 1 writes)
  - fact: helpers run with the lock held by every caller: S19_locked_helper.(*Queue).pushLocked
