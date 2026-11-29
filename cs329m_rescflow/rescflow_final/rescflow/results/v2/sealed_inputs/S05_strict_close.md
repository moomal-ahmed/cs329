# RescFlow analysis of S05_strict_close

- resource `f`: category C, plan REVIEW
  - fact: resource kind: file
  - fact: ends the file twice (double close: already closed when released by Close at line 17 (defer@17 at return@20)); which one is the real end?
  - REVIEW: ends the file twice (double close: already closed when released by Close at line 17 (defer@17 at return@20)); which one is the real end?
