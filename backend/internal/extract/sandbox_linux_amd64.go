package extract

import "golang.org/x/sys/unix"

// sandboxArch is the architecture the filter accepts; 32-bit calls (int
// 0x80) report another one and are refused.
const sandboxArch = unix.AUDIT_ARCH_X86_64

// sandboxX32: x32 calls come with the x86-64 architecture and a flag bit.
const sandboxX32 = true

var sandboxDenied = append([]uint32{unix.SYS_OPEN, unix.SYS_CREAT}, sandboxCommon...)
