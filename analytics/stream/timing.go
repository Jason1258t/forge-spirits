// Package stream measures visible output without keeping response content.
package stream

// Timing uses monotonic offsets from the start of one physical call.
// Feed content in wire order. Events from the same read share an offset.
type Timing struct {
	FirstMs, MaxGapMs *int64
	lastMs, chars     int64
}

// Content counts Unicode code points delivered after the first visible batch.
// Offline traces without sizes can pass zero.
func (t *Timing) Content(atMs, chars int64) {
	if t.FirstMs == nil {
		t.FirstMs = &atMs
	} else {
		gap := atMs - t.lastMs
		if t.MaxGapMs == nil || gap > *t.MaxGapMs {
			t.MaxGapMs = &gap
		}
		if atMs > *t.FirstMs {
			t.chars += chars
		}
	}
	t.lastMs = atMs
}

// Rates excludes startup, trailing usage and terminal events. Token throughput
// estimates one token in the first chunk. Omit tokens for mixed output.
func (t Timing) Rates(tokens *int64) (charsPerSecond, tokensPerSecond *float64) {
	if t.FirstMs == nil || t.lastMs <= *t.FirstMs {
		return nil, nil
	}
	seconds := float64(t.lastMs-*t.FirstMs) / 1000
	if t.chars > 0 {
		rate := float64(t.chars) / seconds
		charsPerSecond = &rate
	}
	if tokens != nil && *tokens > 1 {
		rate := float64(*tokens-1) / seconds
		tokensPerSecond = &rate
	}
	return
}
