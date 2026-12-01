# RescFlow analysis of V15_sqlite_order

- resource `rows`: category A, plan EXPLICIT_CLOSE
  - fact: resource kind: rows
  - fact: released by an explicit close, no defer
- resource `rows`: category A, plan EXPLICIT_CLOSE
  - fact: resource kind: rows
  - fact: released by an explicit close, no defer
- resource `db`: category A, plan OWNED_GUARD
  - fact: resource kind: db
  - fact: defer@94 in V15_sqlite_order.main: registration always; db: value fixed at registration = {db@89}
