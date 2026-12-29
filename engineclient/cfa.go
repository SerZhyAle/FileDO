package engineclient

// Controlled Folder Access (WINDOWS-FILE-ENGINE 0.3 rules 16 and 17). Windows
// still starts filedo.exe when the host is allowed and the engine is not; the
// write is denied and the answer looks like any permission failure. In block
// mode such an answer counts as BlockedOrQuarantined, so the host runs its own
// implementation once.

// controlledFolderAccessBlocks reports whether Controlled Folder Access is in
// block mode on this PC; tests replace it.
var controlledFolderAccessBlocks = systemControlledFolderAccessBlocks

// completedWorkKeys are the `numbers` counters of a FileDO answer that count
// work a run has already done. Planned, scanned and already-there counts are
// not work done by the run.
var completedWorkKeys = []string{
	"addedFiles", "addedFolders", "archivedFiles", "changed", "copiedFiles",
	"created", "createdFiles", "createdFolders", "deleted", "deletedEntries",
	"deletedFiles", "deletedFolders", "files", "filesChanged", "filesCreated",
	"filesDeleted", "filesWritten", "itemsCopied", "itemsMoved", "moved",
	"movedFiles", "movedFolders", "renamedFiles", "replacedFiles", "restored",
	"restoredCount", "resumedFiles", "succeededSteps", "successfulCommands",
	"updatedFiles", "wipedFiles", "writtenFiles",
}

// reportsCompletedItem reports whether r names at least one item the run has
// finished: a positive work counter, or an undo record of the run.
func reportsCompletedItem(r *Response) bool {
	if r.UndoAvailable {
		return true
	}
	for _, k := range completedWorkKeys {
		if n, ok := asWholeInt64(r.Numbers[k]); ok && n > 0 {
			return true
		}
	}
	return false
}

// applyControlledFolderAccess turns a permission-shaped operational failure
// into a BlockedOrQuarantined fallback while Controlled Folder Access is in
// block mode. target-missing counts only when the host has just seen the
// source. A recorded defect, a stop and a run with completed work stay as they
// are.
func applyControlledFolderAccess(res *RunResult, err error, sourceSeen bool) (*RunResult, error) {
	if err != nil || res == nil || res.Response == nil {
		return res, err
	}
	if !res.Decision.Operational || res.Stopped || res.Verdict == VerdictFailed {
		return res, err
	}
	code := normalizeOpCode(res.Outcome.Reason)
	switch code {
	case "permission", "access-denied":
	case "target-missing":
		if !sourceSeen {
			return res, err
		}
	default:
		return res, err
	}
	if reportsCompletedItem(res.Response) || !controlledFolderAccessBlocks() {
		return res, err
	}
	res.Decision = FallbackDecision{AllowFallback: true, Kind: FallbackBlockedOrQuarantined, Code: code}
	return res, &FallbackError{Kind: FallbackBlockedOrQuarantined, Verb: res.Verb, Code: code}
}
