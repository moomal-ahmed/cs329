# RescFlow analysis of S11_begin_with_lock_helper

- resource `tx`: category A, plan OWNERSHIP_RETURN + TX_GUARD
  - fact: resource kind: tx
  - fact: escape: line 24: returned to the caller of S11_begin_with_lock_helper.beginLocked (ownership transfer)
  - fact: defer@32 in S11_begin_with_lock_helper.scenario: registration always; tx: value fixed at registration = {tx@15}
- resource `db`: category A, plan OWNED_GUARD
  - fact: resource kind: db
  - fact: defer@54 in S11_begin_with_lock_helper.main: registration always; db: value fixed at registration = {db@49}
