# RescFlow analysis of V25_cert_holder_update

- struct `certificateHolder` (mutex): category C, plan REVIEW
  - fact: field cert: guarded (6/6 accesses hold mu, 1 writes)
  - fact: field config: unguarded-read (0/4 accesses hold , 0 writes)
  - fact: field transports: inconsistent (1/2 accesses hold mu, 0 writes)
  - REVIEW: field transports is accessed under mu on 1 of 2 accesses but not at testdata/sealed_v3/V25_cert_holder_update/main.go:146 read in V25_cert_holder_update.main: data race, or a deliberate unsynchronized access?
- struct `transport` (mutex): category C, plan REVIEW
  - fact: field closed: inconsistent (2/3 accesses hold mu, 1 writes)
  - REVIEW: field closed is accessed under mu on 2 of 3 accesses but not at testdata/sealed_v3/V25_cert_holder_update/main.go:147 read in V25_cert_holder_update.main: data race, or a deliberate unsynchronized access?
