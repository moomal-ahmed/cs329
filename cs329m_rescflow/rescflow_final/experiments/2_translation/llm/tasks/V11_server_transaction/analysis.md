# RescFlow analysis of V11_server_transaction

- resource `tx`: category A, plan OWNERSHIP_RETURN
  - fact: resource kind: tx
  - fact: escape: line 34: returned to the caller of V11_server_transaction.(*gormDB).Begin (ownership transfer)
  - fact: escape: line 73: stored into memory reachable from input s
- resource `db`: category A, plan OWNED_GUARD
  - fact: resource kind: db
  - fact: defer@106 in V11_server_transaction.main: registration always; db: value fixed at registration = {db@101}
