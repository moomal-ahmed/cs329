# RescFlow analysis of V14_list_config_by_prefix

- resource `rows`: category A, plan ROWS_GUARD
  - fact: resource kind: rows
  - fact: defer@56 in V14_list_config_by_prefix.(*DB).ListConfigByPrefix: registration always; rows: value fixed at registration = {rows@52}
- resource `sqlDB`: category A, plan OWNED_GUARD
  - fact: resource kind: db
  - fact: defer@80 in V14_list_config_by_prefix.main: registration always; sqlDB: value fixed at registration = {sqlDB@75}
