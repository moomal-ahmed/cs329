# RescFlow analysis of S02_open_validate_helper

- resource `f`: category A, plan OWNERSHIP_RETURN + OWNED_GUARD
  - fact: resource kind: file
  - fact: escape: line 28: returned to the caller of S02_open_validate_helper.openNonEmpty (ownership transfer)
  - fact: defer@36 in S02_open_validate_helper.scenario: registration always; f: value fixed at registration = {f@13}
