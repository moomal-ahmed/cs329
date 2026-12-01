# RescFlow analysis of V27_heap_pop

- struct `Heap` (mutex): category C, plan REVIEW
  - fact: field closed: guarded (3/3 accesses hold lock, 1 writes)
  - fact: field data: inconsistent (7/8 accesses hold lock, 0 writes)
  - REVIEW: field data is accessed under lock on 7 of 8 accesses but not at testdata/sealed_v3/V27_heap_pop/main.go:94 read in V27_heap_pop.(*Heap).Add: data race, or a deliberate unsynchronized access?
