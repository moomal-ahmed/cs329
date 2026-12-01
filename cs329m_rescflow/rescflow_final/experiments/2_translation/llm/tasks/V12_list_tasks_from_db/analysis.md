# RescFlow analysis of V12_list_tasks_from_db

- resource `rows`: category A, plan ROWS_GUARD
  - fact: resource kind: rows
  - fact: defer@113 in V12_list_tasks_from_db.(*TaskScheduler).ListAllTasksFromDB: registration always; rows: value fixed at registration = {rows@109}
- resource `db`: category A, plan OWNED_GUARD
  - fact: resource kind: db
  - fact: defer@161 in V12_list_tasks_from_db.main: registration always; db: value fixed at registration = {db@156}
- struct `TaskScheduler` (mutex): category A, plan MUTEX_INNER
  - fact: field db: unguarded-read (0/2 accesses hold , 0 writes)
  - fact: field tasks: guarded (2/2 accesses hold mu, 0 writes)
