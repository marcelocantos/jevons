// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0

package service

// The Mac's last week of CPU, GPU, network, disk I/O, memory and storage, for
// the panel's chart, as facts: the mean of each over an interval of time
// (machine_sample rows). Loadmon keeps the history; nothing is sampled here.
// Its /v1/graph answers on a log age axis, which is folded back into
// intervals fixed in time, so a row once written never changes: one a minute
// for the last hour, one every ten minutes for the last day, one every two
// hours for the last week. An interval still running is not written, so the
// newest point is never a part-filled one.

import (
	"context"
	"errors"
	"fmt"
	"math"
	"slices"
	"time"
)

// machineTiers are the intervals held: their length, and how far back.
var machineTiers = []struct{ seconds, keep int64 }{
	{60, 3600},
	{600, 24 * 3600},
	{7200, 7 * 24 * 3600},
}

const (
	// The columns asked of Loadmon: all it gives to fill the week the first
	// time (or after a silence), and after that enough to resolve the
	// intervals that have just ended.
	machineBackfillColumns = 2000
	machineRecentColumns   = 240
	// Past this long without history, the whole week is read again.
	machineHistoryGap = 5 * time.Minute
)

// machineSample is one interval's means, each a percentage. The last three
// are -1 where Loadmon has no reading: no external drive, or a Loadmon that
// does not keep the series.
type machineSample struct {
	Start, Seconds                    int64
	CPU, GPU, Net, DiskIO, Mem        float64
	DiskIOExt, StorageInt, StorageExt float64
}

// machineSeries are Loadmon's graph names in machineSample's field order. The
// first machineRequired are in every Loadmon; the rest may be absent.
var machineSeries = [...]string{"cpu", "gpu", "net", "disk_io", "mem", "external_disk_io", "internal_disk_used", "external_disk_used"}

const machineRequired = 5

// machineHistory is what one reply of Loadmon's graph says about the
// intervals that had ended by then.
type machineHistory []machineSample

func (s machineSource) history(ctx context.Context, columns int) (machineHistory, error) {
	var graph struct {
		Columns int                   `json:"columns"`
		Newest  float64               `json:"newest_age"`
		Oldest  float64               `json:"oldest_age"`
		At      float64               `json:"ts"`
		Series  map[string][]*float64 `json:"series"`
	}
	if err := s.get(ctx, fmt.Sprintf("/v1/graph?columns=%d", columns), &graph); err != nil {
		return nil, err
	}
	n := graph.Columns
	if n < 1 || graph.Newest <= 0 || graph.Oldest <= graph.Newest || graph.At <= 0 {
		return nil, errors.New("loadmon graph carries no time axis")
	}
	names := machineSeries
	var series [len(machineSeries)][]*float64
	for i, name := range names {
		var present bool
		if series[i], present = graph.Series[name]; !present && i >= machineRequired {
			series[i] = make([]*float64, n)
		}
		if len(series[i]) != n {
			return nil, fmt.Errorf("loadmon graph: series %s has %d of %d columns", name, len(series[i]), n)
		}
	}
	// Column i covers the ages from age(i) down to age(i+1), old to new.
	age := func(i int) float64 {
		return graph.Newest * math.Exp((1-float64(i)/float64(n))*math.Log(graph.Oldest/graph.Newest))
	}
	type sum struct {
		area, covered [len(machineSeries)]float64
	}
	complete := graph.At - graph.Newest
	var out machineHistory
	for _, tier := range machineTiers {
		sums := map[int64]*sum{}
		size := float64(tier.seconds)
		earliest := int64(math.Floor((graph.At-float64(tier.keep))/size)) * tier.seconds
		for i := range n {
			from, to := graph.At-age(i), graph.At-age(i+1)
			for start := max(earliest, int64(math.Floor(from/size))*tier.seconds); float64(start) < to; start += tier.seconds {
				if float64(start)+size > complete {
					break
				}
				overlap := math.Min(to, float64(start)+size) - math.Max(from, float64(start))
				if overlap <= 0 {
					continue
				}
				b := sums[start]
				if b == nil {
					b = &sum{}
					sums[start] = b
				}
				for k := range names {
					if v := series[k][i]; v != nil {
						b.area[k] += *v * overlap
						b.covered[k] += overlap
					}
				}
			}
		}
		for start, b := range sums {
			// An interval the Mac slept through has no point. CPU stands
			// for the sample: Loadmon stores the five together.
			if b.covered[0] < size/10 {
				continue
			}
			mean := func(k int) float64 {
				if b.covered[k] == 0 {
					if k < machineRequired {
						return 0
					}
					return -1
				}
				return math.Round(math.Max(0, math.Min(100, b.area[k]/b.covered[k])))
			}
			out = append(out, machineSample{Start: start, Seconds: tier.seconds,
				CPU: mean(0), GPU: mean(1), Net: mean(2), DiskIO: mean(3), Mem: mean(4),
				DiskIOExt: mean(5), StorageInt: mean(6), StorageExt: mean(7)})
		}
	}
	slices.SortFunc(out, compareSamples)
	return out, nil
}

func compareSamples(a, b machineSample) int {
	if a.Seconds != b.Seconds {
		return int(a.Seconds - b.Seconds)
	}
	return int(a.Start - b.Start)
}

// mergeHistory adds the intervals not yet held and drops those that have
// aged out. An interval already held keeps its figures. It reports whether
// anything changed; the slice held is never altered in place.
func mergeHistory(held []machineSample, read machineHistory, now time.Time) ([]machineSample, bool) {
	keep := map[int64]int64{}
	for _, tier := range machineTiers {
		keep[tier.seconds] = tier.keep
	}
	current := func(s machineSample) bool { return s.Start+s.Seconds > now.Unix()-keep[s.Seconds] }
	out := make([]machineSample, 0, len(held)+len(read))
	changed := false
	for _, s := range held {
		if current(s) {
			out = append(out, s)
		} else {
			changed = true
		}
	}
	for _, s := range read {
		if _, found := slices.BinarySearchFunc(held, s, compareSamples); !found && current(s) {
			out, changed = append(out, s), true
		}
	}
	if !changed {
		return held, false
	}
	slices.SortFunc(out, compareSamples)
	return out, true
}
