# RescFlow analysis of S13_commit_partial_on_error

- resource `tx`: category A, plan TX_GUARD
  - fact: resource kind: tx
  - fact: defer@19 in S13_commit_partial_on_error.scenario: registration always; tx: value fixed at registration = {tx@15}
- resource `db`: category A, plan OWNED_GUARD
  - fact: resource kind: db
  - fact: defer@46 in S13_commit_partial_on_error.main: registration always; db: value fixed at registration = {db@41}
