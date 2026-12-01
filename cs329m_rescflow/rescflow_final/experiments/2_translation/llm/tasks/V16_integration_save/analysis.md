# RescFlow analysis of V16_integration_save

- resource `tx`: category C, plan REVIEW
  - fact: resource kind: tx
  - fact: a path leaves the transaction unfinished (neither committed nor rolled back) (may still be open when V16_integration_save.(*repository).Save returns at line 101 (state Open)); is that intended?
  - fact: a path leaves the transaction unfinished (neither committed nor rolled back) (may still be open when V16_integration_save.(*repository).Save returns at line 106 (state Open)); is that intended?
  - fact: a path leaves the transaction unfinished (neither committed nor rolled back) (may still be open when V16_integration_save.(*repository).Save returns at line 116 (state Open)); is that intended?
  - fact: a path leaves the transaction unfinished (neither committed nor rolled back) (may still be open when V16_integration_save.(*repository).Save returns at line 119 (state Open)); is that intended?
  - REVIEW: a path leaves the transaction unfinished (neither committed nor rolled back) (may still be open when V16_integration_save.(*repository).Save returns at line 101 (state Open)); is that intended?
  - REVIEW: a path leaves the transaction unfinished (neither committed nor rolled back) (may still be open when V16_integration_save.(*repository).Save returns at line 106 (state Open)); is that intended?
  - REVIEW: a path leaves the transaction unfinished (neither committed nor rolled back) (may still be open when V16_integration_save.(*repository).Save returns at line 116 (state Open)); is that intended?
  - REVIEW: a path leaves the transaction unfinished (neither committed nor rolled back) (may still be open when V16_integration_save.(*repository).Save returns at line 119 (state Open)); is that intended?
- resource `db`: category A, plan OWNED_GUARD
  - fact: resource kind: db
  - fact: defer@134 in V16_integration_save.main: registration always; db: value fixed at registration = {db@129}
