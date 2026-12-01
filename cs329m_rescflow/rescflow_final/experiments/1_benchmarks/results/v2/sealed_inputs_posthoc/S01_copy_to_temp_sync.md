# RescFlow analysis of S01_copy_to_temp_sync

- resource `src`: category A, plan OWNED_GUARD
  - fact: resource kind: file
  - fact: defer@17 in S01_copy_to_temp_sync.scenario: registration always; src: value fixed at registration = {src@13}
- resource `dst`: category A, plan RESULT_SLOT_GUARD
  - fact: resource kind: file
  - fact: defer@23 in S01_copy_to_temp_sync.scenario: registration always; dst: cell t9(dst), read at exit; err: cell t0(err), read at exit
  - fact: close error flows into named result "err"
