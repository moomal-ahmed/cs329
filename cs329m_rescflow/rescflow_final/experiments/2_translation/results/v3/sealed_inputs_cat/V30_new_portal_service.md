# RescFlow analysis of V30_new_portal_service

- struct `KubeDNS` (mutex): category A, plan MUTEX_INNER
  - fact: field cache: guarded (3/3 accesses hold cacheLock, 0 writes)
  - fact: field clusterIPServiceMap: guarded (2/2 accesses hold cacheLock, 0 writes)
  - fact: field domain: unguarded-read (0/2 accesses hold , 0 writes)
  - fact: field domainPath: unguarded-read (0/2 accesses hold , 0 writes)
  - fact: field reverseRecordMap: guarded (4/4 accesses hold cacheLock, 0 writes)
