package stream

import "testing"

func TestTiming(t *testing.T) {
	var clock Timing
	n := int64(11)
	clock.Content(4000, 7)
	clock.Content(4000, 8)
	if c, r := clock.Rates(&n); c != nil || r != nil || *clock.MaxGapMs != 0 {
		t.Fatal(c, r)
	}
	clock.Content(4500, 3)
	clock.Content(6000, 9)
	if c, r := clock.Rates(&n); *c != 6 || *r != 5 || *clock.MaxGapMs != 1500 || *clock.FirstMs != 4000 {
		t.Fatal(c, r, clock)
	}
	for _, tokens := range []*int64{nil, new(int64)} {
		if c, r := clock.Rates(tokens); *c != 6 || r != nil {
			t.Fatal(c, r)
		}
	}
}
