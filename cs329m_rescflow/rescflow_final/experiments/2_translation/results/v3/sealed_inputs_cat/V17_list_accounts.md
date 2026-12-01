# RescFlow analysis of V17_list_accounts

- resource `rows`: category A, plan ROWS_GUARD
  - fact: resource kind: rows
  - fact: defer@73 in V17_list_accounts.(*Store).ListAccounts: registration always; rows: value fixed at registration = {rows@68}
- resource `db`: category A, plan OWNED_GUARD
  - fact: resource kind: db
  - fact: defer@102 in V17_list_accounts.main: registration always; db: value fixed at registration = {db@97}
