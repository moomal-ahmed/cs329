# RescFlow analysis of S21_string_reads_unlocked

- struct `Server` (mutex): category C, plan REVIEW
  - fact: field conns: inconsistent (2/3 accesses hold mu, 1 writes)
  - fact: field name: unguarded-read (0/1 accesses hold , 0 writes)
  - fact: field up: inconsistent (1/2 accesses hold mu, 1 writes)
  - REVIEW: field conns is accessed under mu on 2 of 3 accesses but not at testdata/sealed_v2/S21_string_reads_unlocked/main.go:31 read in S21_string_reads_unlocked.(*Server).String: data race, or a deliberate unsynchronized access?
  - REVIEW: field up is accessed under mu on 1 of 2 accesses but not at testdata/sealed_v2/S21_string_reads_unlocked/main.go:31 read in S21_string_reads_unlocked.(*Server).String: data race, or a deliberate unsynchronized access?
