# RescFlow analysis of V24_finish_run

- struct `AsyncSchedulingRunner` (mutex): category C, plan REVIEW
  - fact: field cancelFn: guarded (5/5 accesses hold mu, 2 writes)
  - fact: field cancelRequested: guarded (3/3 accesses hold mu, 2 writes)
  - fact: field cycleNumber: inconsistent (2/3 accesses hold mu, 1 writes)
  - fact: field logs: guarded (2/2 accesses hold mu, 0 writes)
  - fact: field result: guarded (6/6 accesses hold mu, 1 writes)
  - fact: field runDone: guarded (3/3 accesses hold mu, 2 writes)
  - fact: field state: guarded (7/7 accesses hold mu, 4 writes)
  - REVIEW: field cycleNumber is accessed under mu on 2 of 3 accesses but not at testdata/sealed_v3/V24_finish_run/main.go:142 read in V24_finish_run.main: data race, or a deliberate unsynchronized access?
