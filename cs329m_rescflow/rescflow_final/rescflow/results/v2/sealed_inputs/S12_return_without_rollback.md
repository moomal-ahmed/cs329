# RescFlow analysis of S12_return_without_rollback

- resource `tx`: category C, plan REVIEW
  - fact: resource kind: tx
  - fact: a path leaves the transaction unfinished (neither committed nor rolled back) (may still be open when S12_return_without_rollback.scenario returns at line 21 (state Open)); is that intended?
  - REVIEW: a path leaves the transaction unfinished (neither committed nor rolled back) (may still be open when S12_return_without_rollback.scenario returns at line 21 (state Open)); is that intended?
- resource `db`: category A, plan OWNED_GUARD
  - fact: resource kind: db
  - fact: defer@45 in S12_return_without_rollback.main: registration always; db: value fixed at registration = {db@40}
