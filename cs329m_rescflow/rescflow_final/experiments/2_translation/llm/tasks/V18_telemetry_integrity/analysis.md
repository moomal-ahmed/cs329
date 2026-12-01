# RescFlow analysis of V18_telemetry_integrity

- resource `rows`: category A, plan ROWS_GUARD
  - fact: resource kind: rows
  - fact: defer@35 in V18_telemetry_integrity.checkTelemetryDatabaseIntegrity: registration always; rows: value fixed at registration = {rows@31}
- resource `db`: category A, plan OWNED_GUARD
  - fact: resource kind: db
  - fact: defer@73 in V18_telemetry_integrity.main: registration always; db: value fixed at registration = {db@68}
