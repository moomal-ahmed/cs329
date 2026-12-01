# RescFlow analysis of V13_albums_without_images

- resource `rows`: category A, plan ROWS_GUARD
  - fact: resource kind: rows
  - fact: defer@83 in V13_albums_without_images.(*Sqlite).artistsForRelease: registration always; rows: value fixed at registration = {rows@79}
- resource `rows`: category A, plan EXPLICIT_CLOSE
  - fact: resource kind: rows
  - fact: released by an explicit close, no defer
- resource `db`: category A, plan OWNED_GUARD
  - fact: resource kind: db
  - fact: defer@148 in V13_albums_without_images.main: registration always; db: value fixed at registration = {db@143}
