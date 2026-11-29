# RescFlow analysis of S15_batch_loop_per_tx

- resource `tx`: category A, plan TX_GUARD
  - fact: resource kind: tx
  - fact: defer@19 in S15_batch_loop_per_tx.writeBatch: registration always; tx: value fixed at registration = {tx@15}
- resource `db`: category A, plan OWNED_GUARD
  - fact: resource kind: db
  - fact: defer@53 in S15_batch_loop_per_tx.main: registration always; db: value fixed at registration = {db@48}
