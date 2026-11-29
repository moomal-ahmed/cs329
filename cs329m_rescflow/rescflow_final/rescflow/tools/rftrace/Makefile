# Builds librftrace.dylib (macOS only). Usage: make -C tools/rftrace
CC ?= cc
CFLAGS ?= -O2 -Wall -Wextra -Wno-unused-parameter
ARCHS ?= -arch arm64 -arch x86_64

librftrace.dylib: rftrace.c
	$(CC) $(CFLAGS) $(ARCHS) -dynamiclib -o $@ $<

test: librftrace.dylib
	/usr/bin/python3 test_rftrace.py

clean:
	rm -f librftrace.dylib

.PHONY: test clean
