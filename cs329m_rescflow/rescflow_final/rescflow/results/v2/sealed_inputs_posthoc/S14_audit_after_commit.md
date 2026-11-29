# RescFlow analysis of S14_audit_after_commit

- resource `tx`: category C, plan REVIEW
  - fact: resource kind: tx
  - fact: uses the transaction after it is committed or rolled back (use after close at line 29 (call sql.(*Tx).Exec)); Rust ownership rejects this. Which side should own the transaction?
  - REVIEW: uses the transaction after it is committed or rolled back (use after close at line 29 (call sql.(*Tx).Exec)); Rust ownership rejects this. Which side should own the transaction?
- resource `db`: category A, plan OWNED_GUARD
  - fact: resource kind: db
  - fact: defer@46 in S14_audit_after_commit.main: registration always; db: value fixed at registration = {db@41}
