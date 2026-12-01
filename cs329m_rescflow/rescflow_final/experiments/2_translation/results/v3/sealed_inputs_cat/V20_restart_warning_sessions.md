# RescFlow analysis of V20_restart_warning_sessions

- resource `rows`: category A, plan ROWS_GUARD
  - fact: resource kind: rows
  - fact: defer@53 in V20_restart_warning_sessions.sessionsEndingOnRestartWarning: registration always; rows: cell t23(rows), read at exit
- resource `db`: category B, plan GLOBAL_OWNER | OWNED_GUARD
  - fact: resource kind: db
  - fact: escape: line 90: stored in global example.com/rescflow/testdata/sealed_v3/V20_restart_warning_sessions.readDB
  - fact: defer@89 in V20_restart_warning_sessions.main (always) acts on it
