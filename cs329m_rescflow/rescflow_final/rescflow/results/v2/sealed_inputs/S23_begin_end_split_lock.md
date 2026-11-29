# RescFlow analysis of S23_begin_end_split_lock

- struct `Ledger` (mutex): category C, plan REVIEW
  - fact: field balance: guarded (3/3 accesses hold mu, 1 writes)
  - fact: field entries: guarded (3/3 accesses hold mu, 1 writes)
  - REVIEW: S23_begin_end_split_lock.(*Ledger).Begin returns with Ledger.mu locked: the critical section spans functions (Rust would have to return the guard)
  - REVIEW: S23_begin_end_split_lock.(*Ledger).End unlocks Ledger.mu that its caller locked: the critical section spans functions
