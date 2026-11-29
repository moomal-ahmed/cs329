# RescFlow analysis of S04_header_fast_path

- resource `f`: category C, plan REVIEW
  - fact: resource kind: file
  - fact: a path leaves the file open (may still be open when S04_header_fast_path.scenario returns at line 18 (state Open)); is that intended?
  - fact: a path leaves the file open (may still be open when S04_header_fast_path.scenario returns at line 22 (state Open)); is that intended?
  - REVIEW: a path leaves the file open (may still be open when S04_header_fast_path.scenario returns at line 18 (state Open)); is that intended?
  - REVIEW: a path leaves the file open (may still be open when S04_header_fast_path.scenario returns at line 22 (state Open)); is that intended?
