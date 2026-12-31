package main

import (
	"log"
	"os"
	"os/exec"
	"syscall"
	"time"
)

func syncDisks() { syscall.Sync() }

// systemPower restarts the tablet, or powers it off. This Android (4.2.2, Condor's build) has no
// sys.powerctl: setting it did nothing, so Restart and Shut Down never worked (2026-12-31, the
// user, and init.log). Its own reboot command syncs, makes the disks read-only and calls the
// kernel; if the tablet is still up after that, the kernel is asked directly.
func systemPower(off bool) {
	if _, err := os.Stat("/system/bin/reboot"); err != nil {
		return // not the tablet: tests must never restart the machine they run on
	}
	syncDisks()
	requested, args, cmd := "1", []string{}, syscall.LINUX_REBOOT_CMD_RESTART
	if off {
		requested, args, cmd = "0", []string{"-p"}, syscall.LINUX_REBOOT_CMD_POWER_OFF
	}
	// tells the firmware's watchdog that this is meant, as Android's own shutdown does
	exec.Command("/system/bin/setprop", "sys.shutdown.requested", requested).Run()
	c := exec.Command("/system/bin/reboot", args...)
	if err := c.Start(); err != nil {
		log.Printf("power: %v", err)
	}
	time.Sleep(10 * time.Second)
	log.Printf("power: still up after reboot: asking the kernel")
	syncDisks()
	if err := syscall.Reboot(cmd); err != nil {
		log.Printf("power: reboot(2): %v", err)
	}
}
