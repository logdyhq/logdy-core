package http

// The chart asks the same question every tick: same query, same facet
// selection, same group — over a buffer that only grows. Evaluating the
// filter per record per tick (a JSON parse each) made every refresh cost a
// full scan; this keeps the answer and only evaluates what arrived since.
//
// The cache is the incremental histogram: matched records are remembered per
// question, new records are evaluated as they come, and every tick buckets
// the remembered set — O(matches), not O(records × parse).

type histMatch struct {
	ts     int64
	groups []string
}

type histState struct {
	// scannedUpTo is the highest sequence evaluated for this question.
	scannedUpTo uint64
	// evaluated counts records the filter ever saw, for the scan report.
	evaluated int64
	matched   map[uint64]histMatch
}

const histStateCap = 4

// histStateFor returns the state for one question, creating or evicting as
// needed. Callers hold histMu.
func (c *ClientsStruct) histStateFor(key string) *histState {
	if c.histStates == nil {
		c.histStates = map[string]*histState{}
	}
	if state, ok := c.histStates[key]; ok {
		return state
	}

	if len(c.histOrder) >= histStateCap {
		oldest := c.histOrder[0]
		c.histOrder = c.histOrder[1:]
		delete(c.histStates, oldest)
	}

	state := &histState{matched: map[uint64]histMatch{}}
	c.histStates[key] = state
	c.histOrder = append(c.histOrder, key)
	return state
}
