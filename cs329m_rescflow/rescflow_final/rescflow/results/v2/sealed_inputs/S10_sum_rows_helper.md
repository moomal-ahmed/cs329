# RescFlow analysis of S10_sum_rows_helper

- resource `rows`: category A, plan ROWS_GUARD
  - fact: resource kind: rows
  - fact: defer@20 in S10_sum_rows_helper.sumRows: registration always; rows: value fixed at registration = {rows@15}
- resource `tx`: category A, plan TX_GUARD
  - fact: resource kind: tx
  - fact: defer@37 in S10_sum_rows_helper.scenario: registration always; tx: value fixed at registration = {tx@33}
- resource `db`: category A, plan OWNED_GUARD
  - fact: resource kind: db
  - fact: defer@64 in S10_sum_rows_helper.main: registration always; db: value fixed at registration = {db@59}
