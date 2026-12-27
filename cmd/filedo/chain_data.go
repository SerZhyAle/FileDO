package main

import (
	"bytes"
	"encoding/json"
	"sort"
	"unicode/utf8"
)

// `chain --with-data` puts each step's data into the inline answer (FILEDO-1213).
// The data of all steps shares one size budget: small values stay whole and the
// large ones split what is left, so one big step cannot push out the others.

const (
	maxChainDataBytes = 64 << 10
	chainCutMark      = " [cut]"
	chainDataCutKey   = "dataCut"
)

// capChainData fits the data of the inline steps into maxChainDataBytes and
// reports whether anything was cut. A cut step gets data.dataCut=true. The maps
// of the given steps are replaced, never edited in place.
func capChainData(steps []batchStepResult) bool {
	return capChainDataLimit(steps, maxChainDataBytes)
}

// capChainDataLimit fits the data of the inline steps into limit bytes and
// reports whether anything was cut. A non-positive limit falls back to maxChainDataBytes.
func capChainDataLimit(steps []batchStepResult, limit int) bool {
	if limit <= 0 {
		limit = maxChainDataBytes
	}
	sizes := make([]int, len(steps))
	order := make([]int, 0, len(steps))
	total := 0
	for i := range steps {
		if len(steps[i].Data) == 0 {
			continue
		}
		sizes[i] = chainJSONSize(steps[i].Data)
		total += sizes[i]
		order = append(order, i)
	}
	if total <= limit {
		return false
	}
	sort.SliceStable(order, func(a, b int) bool { return sizes[order[a]] < sizes[order[b]] })

	anyCut := false
	remaining := limit
	for n, i := range order {
		share := remaining / (len(order) - n)
		if sizes[i] <= share {
			remaining -= sizes[i]
			continue
		}
		var generic map[string]interface{}
		raw, err := json.Marshal(steps[i].Data)
		if err == nil {
			dec := json.NewDecoder(bytes.NewReader(raw))
			dec.UseNumber()
			err = dec.Decode(&generic)
		}
		out := map[string]interface{}{}
		if err == nil {
			if m, ok := cutChainValue(generic, "", share).(map[string]interface{}); ok {
				out = m
			}
		}
		out[chainDataCutKey] = true
		steps[i].Data = out
		remaining -= min(chainJSONSize(out), remaining)
		anyCut = true
	}
	return anyCut
}

func chainJSONSize(v interface{}) int {
	raw, err := json.Marshal(v)
	if err != nil {
		return 0
	}
	return len(raw)
}

// cutChainValue shortens a decoded JSON value to about budget bytes. Scalars
// other than strings stay whole. The "tail" array keeps its last elements, every
// other array its first ones.
func cutChainValue(v interface{}, key string, budget int) interface{} {
	if chainJSONSize(v) <= budget {
		return v
	}
	switch t := v.(type) {
	case string:
		return cutChainString(t, budget)
	case []interface{}:
		keepEnd := key == "tail"
		kept := make([]interface{}, 0)
		used := 2
		for n := 0; n < len(t); n++ {
			item := t[n]
			if keepEnd {
				item = t[len(t)-1-n]
			}
			size := chainJSONSize(item) + 1
			if used+size > budget {
				// A single huge first element still shows its beginning.
				if len(kept) == 0 {
					kept = append(kept, cutChainValue(item, key, budget-used))
				}
				break
			}
			kept = append(kept, item)
			used += size
		}
		if keepEnd {
			for a, b := 0, len(kept)-1; a < b; a, b = a+1, b-1 {
				kept[a], kept[b] = kept[b], kept[a]
			}
		}
		return kept
	case map[string]interface{}:
		keys := make([]string, 0, len(t))
		sizes := make(map[string]int, len(t))
		for k, item := range t {
			keys = append(keys, k)
			sizes[k] = chainJSONSize(item)
		}
		sort.Slice(keys, func(a, b int) bool {
			if sizes[keys[a]] != sizes[keys[b]] {
				return sizes[keys[a]] < sizes[keys[b]]
			}
			return keys[a] < keys[b]
		})
		out := make(map[string]interface{}, len(t))
		remaining := budget - 2
		for n, k := range keys {
			overhead := len(k) + 4
			share := remaining/(len(keys)-n) - overhead
			out[k] = cutChainValue(t[k], k, share)
			remaining -= chainJSONSize(out[k]) + overhead
		}
		return out
	}
	return v
}

// cutChainString keeps the longest rune-bounded prefix whose JSON form, with the
// cut mark, fits budget.
func cutChainString(s string, budget int) string {
	lo, hi := 0, min(len(s), max(budget, 0))
	for lo < hi {
		mid := (lo + hi + 1) / 2
		if chainJSONSize(s[:runeFloor(s, mid)]+chainCutMark) <= budget {
			lo = mid
		} else {
			hi = mid - 1
		}
	}
	return s[:runeFloor(s, lo)] + chainCutMark
}

func runeFloor(s string, n int) int {
	for n > 0 && n < len(s) && !utf8.RuneStart(s[n]) {
		n--
	}
	return n
}
