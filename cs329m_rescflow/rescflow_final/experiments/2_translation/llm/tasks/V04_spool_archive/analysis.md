# RescFlow analysis of V04_spool_archive

- resource `f`: category A, plan EXPLICIT_CLOSE
  - fact: resource kind: file
  - fact: released by an explicit close, no defer
- resource `in`: category A, plan OWNED_GUARD
  - fact: resource kind: file
  - fact: defer@71 in V04_spool_archive.main: registration always; in: value fixed at registration = {in@66}
