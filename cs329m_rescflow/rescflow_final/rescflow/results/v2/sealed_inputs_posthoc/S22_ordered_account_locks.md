# RescFlow analysis of S22_ordered_account_locks

- struct `Account` (mutex): category C, plan REVIEW
  - fact: field balance: inconsistent (1/5 accesses hold mu, 2 writes)
  - REVIEW: field balance is accessed under mu on 1 of 5 accesses but not at testdata/sealed_v2/S22_ordered_account_locks/main.go:35 read in S22_ordered_account_locks.(*Bank).transfer; testdata/sealed_v2/S22_ordered_account_locks/main.go:35 write in S22_ordered_account_locks.(*Bank).transfer; testdata/sealed_v2/S22_ordered_account_locks/main.go:36 read in S22_ordered_account_locks.(*Bank).transfer; testdata/sealed_v2/S22_ordered_account_locks/main.go:36 write in S22_ordered_account_locks.(*Bank).transfer: data race, or a deliberate unsynchronized access?
