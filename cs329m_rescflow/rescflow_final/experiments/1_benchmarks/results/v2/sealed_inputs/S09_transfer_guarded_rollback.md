# RescFlow analysis of S09_transfer_guarded_rollback

- resource `tx`: category A, plan TX_GUARD
  - fact: resource kind: tx
  - fact: defer@19 in S09_transfer_guarded_rollback.scenario: registration always; err: cell t0(err), read at exit; tx: cell t1(tx), read at exit
- resource `db`: category A, plan OWNED_GUARD
  - fact: resource kind: db
  - fact: defer@49 in S09_transfer_guarded_rollback.main: registration always; db: value fixed at registration = {db@44}
