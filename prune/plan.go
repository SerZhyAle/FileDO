package prune

import (
	"sort"
	"strings"
	"time"

	"filedo/inspectrule"
)

const (
	// Remove reasons.
	ReasonOlderThan         = "older-than"
	ReasonOverFileCap       = "over-file-cap"
	ReasonOverSizeCap       = "over-size-cap"
	ReasonExceedsKeepNewest = "exceeds-keep-newest"

	// Keep reasons.
	ReasonPinned        = "pinned"
	ReasonExcluded      = "excluded"
	ReasonKeepNewest    = "keep-newest"
	ReasonWithinAge     = "within-age"
	ReasonWithinFileCap = "within-file-cap"
	ReasonWithinSizeCap = "within-size-cap"
	ReasonWithinRules   = "within-rules"
	ReasonNotDated      = "not-dated"
	ReasonLocked        = "locked"
)

// PlanOptions configures planning time and optional locked-item filtering.
type PlanOptions struct {
	Now         time.Time
	LockChecker func(Item) (locked bool, reason string)
}

// Plan is the deterministic dry-run retention decision for a scanned root.
type Plan struct {
	Root          string
	Policy        Policy
	Now           time.Time
	ScannedItems  int
	Candidates    []Item
	Kept          []Item
	SkippedLocked []Item
	Skipped       []SkippedEntry
	SkippedLinks  int
	Unreadable    []UnreadableEntry
	NotUnitFiles  []Item
	BudgetWarning bool
	ReclaimBytes  int64
	KeptBytes     int64
	TotalBytes    int64
}

// BuildPlan validates policy, scans root without following reparse points, and
// returns the deterministic retention plan without modifying disk state.
func BuildPlan(root string, policy Policy, opts PlanOptions) (*Plan, error) {
	normExcludes, err := normalizeExcludePatterns(policy.ExcludePatterns)
	if err != nil {
		return nil, err
	}
	if err := policy.Validate(); err != nil {
		return nil, err
	}
	scan, err := Scan(root, policy)
	if err != nil {
		return nil, err
	}
	return planWithNormalized(scan, policy, normExcludes, opts), nil
}

// PlanItems validates policy and evaluates an already-collected ScanResult.
func PlanItems(scan *ScanResult, policy Policy, opts PlanOptions) (*Plan, error) {
	normExcludes, err := normalizeExcludePatterns(policy.ExcludePatterns)
	if err != nil {
		return nil, err
	}
	if err := policy.Validate(); err != nil {
		return nil, err
	}
	return planWithNormalized(scan, policy, normExcludes, opts), nil
}

func planWithNormalized(scan *ScanResult, policy Policy, normExcludes []string, opts PlanOptions) *Plan {
	now := opts.Now
	if now.IsZero() {
		now = time.Now()
	}
	plan := &Plan{
		Policy:        policy,
		Now:           now,
		Candidates:    []Item{},
		Kept:          []Item{},
		SkippedLocked: []Item{},
		Skipped:       []SkippedEntry{},
		Unreadable:    []UnreadableEntry{},
		NotUnitFiles:  []Item{},
	}
	if scan == nil {
		return plan
	}
	plan.Root = scan.Root
	plan.ScannedItems = len(scan.Items)
	plan.Skipped = append(plan.Skipped, scan.Skipped...)
	plan.SkippedLinks = scan.SkippedLinks
	plan.Unreadable = append(plan.Unreadable, scan.Unreadable...)
	plan.NotUnitFiles = append(plan.NotUnitFiles, scan.NotUnitFiles...)

	items := make([]Item, len(scan.Items))
	copy(items, scan.Items)
	sortItems(items, policy.Sort)

	pinSet := normalizePinSet(policy.PinNames)
	eligible := make([]Item, 0, len(items))
	kept := make([]Item, 0, len(items))
	for _, it := range items {
		it.KeepReason = ""
		it.RemoveReason = ""
		it.Reason = ""
		switch {
		case it.Project != "":
			it.KeepReason = ReasonProject
			it.Reason = ReasonProject + ": " + it.Project
			kept = append(kept, it)
		case isPinned(pinSet, it):
			it.KeepReason = ReasonPinned
			it.Reason = ReasonPinned
			kept = append(kept, it)
		case len(normExcludes) > 0 && inspectrule.MatchName(normExcludes, it.Name, it.RelativePath):
			it.KeepReason = ReasonExcluded
			it.Reason = ReasonExcluded
			kept = append(kept, it)
		case policy.Units && policy.DatedOnly && !it.Dated:
			it.KeepReason = ReasonNotDated
			it.Reason = ReasonNotDated
			kept = append(kept, it)
		default:
			eligible = append(eligible, it)
		}
	}

	unprotected := eligible
	if policy.HasKeepNewest {
		keepN := policy.KeepNewest
		if keepN > len(eligible) {
			keepN = len(eligible)
		}
		for i := 0; i < keepN; i++ {
			it := eligible[i]
			it.KeepReason = ReasonKeepNewest
			it.Reason = ReasonKeepNewest
			kept = append(kept, it)
		}
		unprotected = eligible[keepN:]
	}

	candidates := make([]Item, 0)
	if policy.HasKeepNewest && !policy.HasOlderThan && !policy.HasMaxSize && !policy.HasMaxFiles {
		for _, it := range unprotected {
			it.RemoveReason = ReasonExceedsKeepNewest
			it.Reason = ReasonExceedsKeepNewest
			candidates = append(candidates, it)
		}
		unprotected = nil
	}

	survivors := unprotected
	if policy.HasOlderThan {
		cutoff := now.Add(-policy.OlderThan)
		survivors = make([]Item, 0, len(unprotected))
		for _, it := range unprotected {
			if it.EffectiveTime.Before(cutoff) {
				it.RemoveReason = ReasonOlderThan
				it.Reason = ReasonOlderThan
				candidates = append(candidates, it)
				continue
			}
			survivors = append(survivors, it)
		}
	}

	if policy.HasMaxFiles {
		keptCount := len(kept) + len(survivors)
		if keptCount > policy.MaxFiles {
			evict := make([]bool, len(survivors))
			for i := len(survivors) - 1; i >= 0 && keptCount > policy.MaxFiles; i-- {
				evict[i] = true
				keptCount--
			}
			remaining := make([]Item, 0, len(survivors))
			for i, it := range survivors {
				if evict[i] {
					it.RemoveReason = ReasonOverFileCap
					it.Reason = ReasonOverFileCap
					candidates = append(candidates, it)
					continue
				}
				remaining = append(remaining, it)
			}
			survivors = remaining
		}
	}

	if policy.HasMaxSize {
		var keptBytes int64
		for _, it := range kept {
			keptBytes += it.SizeBytes
		}
		for _, it := range survivors {
			keptBytes += it.SizeBytes
		}
		if keptBytes > policy.MaxSizeBytes {
			evict := make([]bool, len(survivors))
			for i := len(survivors) - 1; i >= 0 && keptBytes > policy.MaxSizeBytes; i-- {
				evict[i] = true
				keptBytes -= survivors[i].SizeBytes
			}
			remaining := make([]Item, 0, len(survivors))
			for i, it := range survivors {
				if evict[i] {
					it.RemoveReason = ReasonOverSizeCap
					it.Reason = ReasonOverSizeCap
					candidates = append(candidates, it)
					continue
				}
				remaining = append(remaining, it)
			}
			survivors = remaining
		}
	}

	activeRules := 0
	if policy.HasOlderThan {
		activeRules++
	}
	if policy.HasMaxFiles {
		activeRules++
	}
	if policy.HasMaxSize {
		activeRules++
	}
	survivorReason := ReasonWithinRules
	if activeRules == 1 {
		switch {
		case policy.HasOlderThan:
			survivorReason = ReasonWithinAge
		case policy.HasMaxFiles:
			survivorReason = ReasonWithinFileCap
		case policy.HasMaxSize:
			survivorReason = ReasonWithinSizeCap
		}
	}
	for _, it := range survivors {
		it.KeepReason = survivorReason
		it.Reason = survivorReason
		kept = append(kept, it)
	}

	sortItems(candidates, policy.Sort)
	for _, it := range candidates {
		if opts.LockChecker != nil {
			if locked, detail := opts.LockChecker(it); locked {
				it.RemoveReason = ""
				it.KeepReason = ReasonLocked
				detail = strings.TrimSpace(detail)
				if detail != "" {
					it.Reason = ReasonLocked + ": " + detail
				} else {
					it.Reason = ReasonLocked
				}
				plan.SkippedLocked = append(plan.SkippedLocked, it)
				kept = append(kept, it)
				continue
			}
		}
		plan.Candidates = append(plan.Candidates, it)
	}

	sortItems(kept, policy.Sort)
	sortItems(plan.SkippedLocked, policy.Sort)
	plan.Kept = kept

	for _, it := range plan.Candidates {
		plan.ReclaimBytes += it.SizeBytes
	}
	for _, it := range plan.Kept {
		plan.KeptBytes += it.SizeBytes
	}
	plan.TotalBytes = plan.ReclaimBytes + plan.KeptBytes
	if (policy.HasMaxSize && plan.KeptBytes > policy.MaxSizeBytes) ||
		(policy.HasMaxFiles && len(plan.Kept) > policy.MaxFiles) {
		plan.BudgetWarning = true
	}
	return plan
}

func isPinned(pinSet map[string]struct{}, it Item) bool {
	if len(pinSet) == 0 {
		return false
	}
	if _, ok := pinSet[normalizePattern(it.Name)]; ok {
		return true
	}
	_, ok := pinSet[normalizePattern(it.RelativePath)]
	return ok
}

func sortItems(items []Item, mode string) {
	if mode == SortName {
		sort.Slice(items, func(i, j int) bool {
			li := strings.ToLower(items[i].RelativePath)
			lj := strings.ToLower(items[j].RelativePath)
			if li != lj {
				return li > lj
			}
			return items[i].RelativePath > items[j].RelativePath
		})
		return
	}
	sortItemsNewestFirst(items)
}

func sortItemsNewestFirst(items []Item) {
	sort.Slice(items, func(i, j int) bool {
		if !items[i].EffectiveTime.Equal(items[j].EffectiveTime) {
			return items[i].EffectiveTime.After(items[j].EffectiveTime)
		}
		li := strings.ToLower(items[i].RelativePath)
		lj := strings.ToLower(items[j].RelativePath)
		if li != lj {
			return li < lj
		}
		return items[i].RelativePath < items[j].RelativePath
	})
}
