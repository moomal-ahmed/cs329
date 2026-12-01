# RescFlow analysis of V01_du

- resource `fd`: category C, plan REVIEW
  - fact: resource kind: file
  - fact: a path leaves the file open (may still be open when V01_du._du returns at line 45 (state Open)); is that intended?
  - REVIEW: a path leaves the file open (may still be open when V01_du._du returns at line 45 (state Open)); is that intended?
