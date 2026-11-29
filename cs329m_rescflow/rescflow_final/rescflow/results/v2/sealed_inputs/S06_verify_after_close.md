# RescFlow analysis of S06_verify_after_close

- resource `f`: category C, plan REVIEW
  - fact: resource kind: file
  - fact: uses the file after it is closed (use after close at line 21 (call S06_verify_after_close.useFile)); Rust ownership rejects this. Which side should own the file?
  - REVIEW: uses the file after it is closed (use after close at line 21 (call S06_verify_after_close.useFile)); Rust ownership rejects this. Which side should own the file?
