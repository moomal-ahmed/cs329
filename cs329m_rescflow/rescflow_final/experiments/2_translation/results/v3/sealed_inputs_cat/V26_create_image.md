# RescFlow analysis of V26_create_image

- struct `manager` (mutex): category B, plan MUTEX_INNER + LOCKED_HELPER
  - fact: field images: guarded (7/7 accesses hold createMu, 0 writes)
  - fact: field ociClient: unguarded-read (0/2 accesses hold , 0 writes)
  - fact: field queue: guarded (4/4 accesses hold createMu, 1 writes)
  - fact: helpers run with the lock held by every caller: V26_create_image.(*manager).checkCachedMachinePlatform, V26_create_image.(*manager).createAndQueueImage, V26_create_image.(*manager).reuseExistingImage
