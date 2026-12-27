package gateway

import (
	"encoding/json"
	"slices"
	"time"
)

// SpeedStats is a display-only summary of successful live calls. Each metric
// has its own coverage. A tool-only reply can contribute duration but no text.
type SpeedStats struct {
	Calls     int           `json:"calls"`
	Successes int           `json:"successes"`
	TTFT      *Distribution `json:"ttftMs,omitempty"`
	Duration  *Distribution `json:"durationMs,omitempty"`
	MaxGap    *Distribution `json:"maxGapMs,omitempty"`
	Chars     *Distribution `json:"charsPerSecond,omitempty"`
	Tokens    *Distribution `json:"tokensPerSecond,omitempty"`
}

type Distribution struct {
	Samples int       `json:"samples"`
	Median  float64   `json:"median"`
	P95     *float64  `json:"p95"`
	LastAt  time.Time `json:"lastAt"`
}

type speedSample struct {
	At                                    int64
	Status                                string
	TTFT, Duration, MaxGap, Chars, Tokens *float64
}

func summarizeSpeed(data []byte, now time.Time) (*SpeedStats, error) {
	if len(data) == 0 {
		return nil, nil
	}
	var samples []speedSample
	if err := json.Unmarshal(data, &samples); err != nil {
		return nil, err
	}
	var stats SpeedStats
	var ttft, duration, gap, chars, tokens measurements
	for _, s := range samples {
		if s.At <= 0 || s.At > now.UnixNano() {
			continue
		}
		stats.Calls++
		if s.Status != "success" {
			continue
		}
		stats.Successes++
		ttft.add(s.TTFT, s.At)
		duration.add(s.Duration, s.At)
		gap.add(s.MaxGap, s.At)
		chars.add(s.Chars, s.At)
		tokens.add(s.Tokens, s.At)
	}
	if stats.Calls == 0 {
		return nil, nil
	}
	stats.TTFT, stats.Duration, stats.MaxGap = ttft.distribution(), duration.distribution(), gap.distribution()
	stats.Chars, stats.Tokens = chars.distribution(), tokens.distribution()
	return &stats, nil
}

type measurements struct {
	values []float64
	latest int64
}

func (m *measurements) add(value *float64, at int64) {
	if value == nil || *value < 0 {
		return
	}
	m.values = append(m.values, *value)
	m.latest = max(m.latest, at)
}
func (m measurements) distribution() *Distribution {
	a := m.values
	n := len(a)
	if n == 0 {
		return nil
	}
	slices.Sort(a)
	d := &Distribution{Samples: n, LastAt: time.Unix(0, m.latest).UTC(), Median: (a[(n-1)/2] + a[n/2]) / 2}
	if n >= 20 {
		p95 := a[(n*95+99)/100-1]
		d.P95 = &p95
	}
	return d
}
