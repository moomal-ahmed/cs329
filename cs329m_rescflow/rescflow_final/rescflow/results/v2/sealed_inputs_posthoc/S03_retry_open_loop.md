# RescFlow analysis of S03_retry_open_loop

- resource `f`: category C, plan REVIEW
  - fact: resource kind: file
  - fact: a path leaves the file open (may still be open when S03_retry_open_loop.scenario returns at line 21 (state Open)); is that intended?
  - REVIEW: a path leaves the file open (may still be open when S03_retry_open_loop.scenario returns at line 21 (state Open)); is that intended?
