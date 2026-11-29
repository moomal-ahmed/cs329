# RescFlow analysis of S22_ordered_account_locks

- struct `Account` (mutex): category C, plan REVIEW
  - fact: field balance: unguarded-written (0/5 accesses hold , 2 writes)
  - REVIEW: t23.mu unlocked at function exit (deferred) while not locked on any path (fatal error in Go)
  - REVIEW: t12.mu unlocked at function exit (deferred) while not locked on any path (fatal error in Go)
  - REVIEW: t6.mu may still be locked when S22_ordered_account_locks.(*Bank).transfer returns (locked on some paths only)
  - REVIEW: t17.mu may still be locked when S22_ordered_account_locks.(*Bank).transfer returns (locked on some paths only)
  - REVIEW: t10.mu unlocked at function exit (deferred) while not locked on any path (fatal error in Go)
  - REVIEW: t4.mu may still be locked when S22_ordered_account_locks.(*Bank).balance returns (locked on some paths only)
