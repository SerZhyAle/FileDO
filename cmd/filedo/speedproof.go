//go:build speedproof

package main

import "time"

// A build with the tag `speedproof` is deliberately slow by 20 ms in the session read:
// tests/check-speed-budget.ps1 -ProveFailure shows that the speed gate refuses it. No shipped
// build has the tag.
func init() {
	speedProofDelay = func() { time.Sleep(20 * time.Millisecond) }
}
