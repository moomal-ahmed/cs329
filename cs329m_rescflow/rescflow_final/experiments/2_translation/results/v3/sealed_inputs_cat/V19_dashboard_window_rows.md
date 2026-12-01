# RescFlow analysis of V19_dashboard_window_rows

- resource `rows`: category C, plan REVIEW
  - fact: resource kind: rows
  - fact: a path leaves the rows open (may still be open when V19_dashboard_window_rows.(*SQLitePIIMappingDB).DashboardWindowRows returns at line 83 (state MaybeOpen)); is that intended?
  - fact: a path leaves the rows open (may still be open when V19_dashboard_window_rows.(*SQLitePIIMappingDB).DashboardWindowRows returns at line 87 (state Open|Closed|Failed)); is that intended?
  - REVIEW: a path leaves the rows open (may still be open when V19_dashboard_window_rows.(*SQLitePIIMappingDB).DashboardWindowRows returns at line 83 (state MaybeOpen)); is that intended?
  - REVIEW: a path leaves the rows open (may still be open when V19_dashboard_window_rows.(*SQLitePIIMappingDB).DashboardWindowRows returns at line 87 (state Open|Closed|Failed)); is that intended?
- resource `rows`: category C, plan REVIEW
  - fact: resource kind: rows
  - fact: a path leaves the rows open (may still be open when V19_dashboard_window_rows.(*SQLitePIIMappingDB).DashboardWindowRows returns at line 83 (state MaybeOpen)); is that intended?
  - fact: a path leaves the rows open (may still be open when V19_dashboard_window_rows.(*SQLitePIIMappingDB).DashboardWindowRows returns at line 87 (state Open|Closed|Failed)); is that intended?
  - REVIEW: a path leaves the rows open (may still be open when V19_dashboard_window_rows.(*SQLitePIIMappingDB).DashboardWindowRows returns at line 83 (state MaybeOpen)); is that intended?
  - REVIEW: a path leaves the rows open (may still be open when V19_dashboard_window_rows.(*SQLitePIIMappingDB).DashboardWindowRows returns at line 87 (state Open|Closed|Failed)); is that intended?
- resource `db`: category A, plan OWNED_GUARD
  - fact: resource kind: db
  - fact: defer@149 in V19_dashboard_window_rows.main: registration always; db: value fixed at registration = {db@144}
