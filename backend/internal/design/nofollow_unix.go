//go:build !windows

package design

import "syscall"

const noFollowFlag = syscall.O_NOFOLLOW
