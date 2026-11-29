package main

import (
	"os"
	"runtime/debug"
)

// defaultMemLimit is the heap fogd's collector aims to stay under. fogd
// idles near 250 MB; its bursts (a thumbnail decode, a restore) briefly
// went past a gigabyte, because Go lets the heap reach twice what is live
// before it collects. A soft limit makes the collector run sooner as the
// heap nears it. It is a target, not a cap: past it fogd collects harder
// but never fails an allocation.
const defaultMemLimit = 512 << 20

// setMemLimit applies defaultMemLimit unless GOMEMLIMIT is set, in which
// case the runtime has already applied that (including "off"). fogd.service
// sets the variable; this covers fogd started any other way — the Proxmox
// scripts' units from before it, a dev run.
func setMemLimit() {
	if _, ok := os.LookupEnv("GOMEMLIMIT"); ok {
		return
	}
	debug.SetMemoryLimit(defaultMemLimit)
}
