# RescFlow analysis of V02_sync_result_save

- resource `syncFile`: category A, plan OWNED_GUARD
  - fact: resource kind: file
  - fact: defer@69 in V02_sync_result_save.(*syncResult).save: registration always; syncFile: cell t30(syncFile), read at exit; resultFile: cell t12(resultFile), read at exit
