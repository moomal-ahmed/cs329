# RescFlow analysis of S16_explicit_rollback_branches

- resource `tx`: category A, plan EXPLICIT_END
  - fact: resource kind: tx
  - fact: released by an explicit close, no defer
- resource `db`: category A, plan OWNED_GUARD
  - fact: resource kind: db
  - fact: defer@46 in S16_explicit_rollback_branches.main: registration always; db: value fixed at registration = {db@41}
