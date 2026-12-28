package gifwebp

import "golang.org/x/sys/unix"

const lockProcessor = unix.AUDIT_ARCH_X86_64

// Those that only this processor's list has. What is called the other way it has (x32) carries a bit
// in its number that none of the numbers here has.
var callsLeftHere = []uint32{unix.SYS_EPOLL_WAIT}
