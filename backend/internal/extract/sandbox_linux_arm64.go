package extract

import "golang.org/x/sys/unix"

// sandboxArch is the architecture the filter accepts; 32-bit ARM calls
// report another one and are refused.
const sandboxArch = unix.AUDIT_ARCH_AARCH64

// sandboxX32: arm64 has no x32-like ABI.
const sandboxX32 = false

// arm64 has no open(2) or creat(2): openat covers both.
var sandboxDenied = sandboxCommon
