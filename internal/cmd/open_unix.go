//go:build unix

package cmd

import "syscall"

// openNonblock keeps opening a FIFO given as --plan from blocking before its
// type is checked.
const openNonblock = syscall.O_NONBLOCK
