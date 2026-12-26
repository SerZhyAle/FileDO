package main

import (
	"encoding/json"
	"os"

	"filedo/statedir"
)

const (
	vdRecoveryExt = ".recovery.json"

	vdRecoveryKindUncleanRO  = "unclean_ro"
	vdRecoveryKindRemount    = "remount"
	vdRecoveryKindReconnect  = "reconnect"
	vdRecoveryKindAutoRepair = "auto_repair"

	vdRecoveryStateRetrying  = "retrying"
	vdRecoveryStateMountedRO = "mounted_ro"
	vdRecoveryStateRecovered = "recovered"
	vdRecoveryStateFailed    = "failed"

	vdRecoveryCheckClean    = "clean"
	vdRecoveryCheckProblems = "problems"
	vdRecoveryCheckFailed   = "failed"
	vdRecoveryCheckSkipped  = "skipped"
)

// vdSnapRecovery records the latest automatic recovery status of a container
// in statedir (`vd-<id>.recovery.json`) and surfaces through `vd status json`
// as an additive `recovery` field on the container row.
type vdSnapRecovery struct {
	Kind       string  `json:"kind"`
	State      string  `json:"state"`
	Check      string  `json:"check,omitempty"`
	At         vdStamp `json:"at"`
	Attempts   int     `json:"attempts,omitempty"`
	Reason     string  `json:"reason,omitempty"`
	ReportTail string  `json:"report_tail,omitempty"`
}

func vdReadRecovery(containerID string) (*vdSnapRecovery, bool) {
	if containerID == "" {
		return nil, false
	}
	p, err := vdSidePath(containerID, vdRecoveryExt)
	if err != nil {
		return nil, false
	}
	b, err := os.ReadFile(p)
	if err != nil {
		return nil, false
	}
	var rec vdSnapRecovery
	if json.Unmarshal(b, &rec) != nil {
		return nil, false
	}
	return &rec, true
}

func vdWriteRecovery(containerID string, rec vdSnapRecovery) error {
	if containerID == "" {
		return nil
	}
	// A failed automatic check stays on record until a manual repair clears it:
	// no other recovery kind overwrites it.
	if rec.Kind != vdRecoveryKindAutoRepair && vdFailedAutoRepair(containerID) {
		return nil
	}
	p, err := vdSidePath(containerID, vdRecoveryExt)
	if err != nil {
		return err
	}
	b, err := json.Marshal(rec)
	if err != nil {
		return err
	}
	return statedir.WriteFileAtomic(p, b, 0o600)
}

func vdClearRecovery(containerID string) {
	if containerID == "" {
		return
	}
	if p, err := vdSidePath(containerID, vdRecoveryExt); err == nil {
		_ = os.Remove(p)
	}
}

// vdFilterRecovery suppresses stale sidecar records that no longer match the
// live container state observed in the current snapshot.
func vdFilterRecovery(row *vdSnapContainer, rec *vdSnapRecovery) *vdSnapRecovery {
	if row == nil || rec == nil || rec.Kind == "" || rec.State == "" {
		return nil
	}
	switch rec.Kind {
	case vdRecoveryKindUncleanRO:
		if row.Clean != nil && *row.Clean {
			return nil
		}
	case vdRecoveryKindRemount:
		if rec.State == vdRecoveryStateRecovered && (row.Mount == nil || !row.Mount.ServerAlive) {
			return nil
		}
		if rec.State == vdRecoveryStateRetrying && row.Mount != nil && row.Mount.ServerAlive {
			return nil
		}
	case vdRecoveryKindReconnect:
		if rec.State == vdRecoveryStateRetrying && row.File == "ok" {
			return nil
		}
		if rec.State == vdRecoveryStateRecovered && row.File != "ok" {
			return nil
		}
	case vdRecoveryKindAutoRepair:
		// Failed auto-repair stays visible until manual repair succeeds and clears
		// the sidecar (FDD-BEHAVIOUR section 13.A.5); a successful auto-repair also
		// stays visible until cleared or superseded on the next clean cycle.
	}
	cp := *rec
	return &cp
}
