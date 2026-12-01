# RescFlow analysis of V28_upload_userdata_script

- struct `App` (mutex): category C, plan REVIEW
  - fact: field customDeploymentService: inconsistent (2/4 accesses hold mu, 2 writes)
  - fact: field project: inconsistent (2/3 accesses hold mu, 1 writes)
  - REVIEW: field customDeploymentService is accessed under mu on 2 of 4 accesses but not at testdata/sealed_v3/V28_upload_userdata_script/main.go:229 write in V28_upload_userdata_script.main; testdata/sealed_v3/V28_upload_userdata_script/main.go:232 write in V28_upload_userdata_script.main: data race, or a deliberate unsynchronized access?
  - REVIEW: field project is accessed under mu on 2 of 3 accesses but not at testdata/sealed_v3/V28_upload_userdata_script/main.go:222 write in V28_upload_userdata_script.main: data race, or a deliberate unsynchronized access?
