package harness

import (
	"maps"
	"syscall"
	"time"

	"golang.org/x/sys/unix"
)

// A group-wide SIGKILL can miss a concurrent fork on Darwin. The new
// orphan retains the output descriptors and can keep running after Wait.
// Freeze the group before killing it, including any late arrivals.
func killProcessGroup(pgid int) {
	deadline := time.Now().Add(100 * time.Millisecond)
	freezeUntil := deadline.Add(-25 * time.Millisecond)
	var previous map[int32]struct{}
	for time.Now().Before(freezeUntil) {
		if err := syscall.Kill(-pgid, syscall.SIGSTOP); err != nil {
			if err == syscall.ESRCH {
				return
			}
			break
		}
		members, err := unix.SysctlKinfoProcSlice("kern.proc.pgrp", pgid)
		if err != nil {
			break
		}
		// During fork the parent can report SSTOP before the new child
		// appears. Require the same stopped membership twice.
		stopped := make(map[int32]struct{}, len(members))
		for _, member := range members {
			const sstop, szomb = 4, 5 // Darwin sys/proc.h
			if state := member.Proc.P_stat; state != sstop && state != szomb {
				continue
			}
			stopped[member.Proc.P_pid] = struct{}{}
		}
		if len(stopped) != len(members) {
			stopped = nil
		}
		if len(stopped) > 0 && maps.Equal(previous, stopped) {
			break
		}
		previous = stopped
		time.Sleep(5 * time.Millisecond)
	}
	// A fork can still complete after the last stopped snapshot, especially
	// if the deadline elapsed under load. Recheck the same group after the
	// signal and stop immediately when only zombies remain.
	for {
		if syscall.Kill(-pgid, syscall.SIGKILL) != nil || !time.Now().Before(deadline) {
			return
		}
		time.Sleep(5 * time.Millisecond)
		members, err := unix.SysctlKinfoProcSlice("kern.proc.pgrp", pgid)
		if err != nil {
			return
		}
		live := false
		for _, member := range members {
			if member.Proc.P_stat != 5 { // SZOMB
				live = true
				break
			}
		}
		if !live {
			return
		}
	}
}
