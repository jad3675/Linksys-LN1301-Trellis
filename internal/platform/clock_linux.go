package platform

import "syscall"

// staUnsync is the kernel's "clock not synchronised" status bit.
const staUnsync = 0x0040

// ClockSynced reports whether the kernel considers the clock synchronised,
// which ntpd marks once it is disciplining it. Read-only: Modes is 0.
func (p *Platform) ClockSynced() bool {
	var tx syscall.Timex
	if _, err := syscall.Adjtimex(&tx); err != nil {
		return false
	}
	return tx.Status&staUnsync == 0
}
