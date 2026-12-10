package main

import "syscall"

// prSetTHPDisable is PR_SET_THP_DISABLE: the process gets no transparent huge pages.
const prSetTHPDisable = 41

// A kernel that gives huge pages to every anonymous mapping (Alpine's default) backs each touched 2 MB of the
// heap with 2 MB of memory: a server with a few megabytes of live data was measured at 32 MB of huge pages.
// The server is small and its memory is not accessed in large runs, so it takes the base pages.
func init() {
	syscall.RawSyscall(syscall.SYS_PRCTL, prSetTHPDisable, 1, 0)
}
