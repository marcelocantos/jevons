// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0

package service

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"net/http"
	"net/http/httptest"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

// A stand-in for Loadmon's loopback API, with the fields the collector reads.
type fakeLoadmon struct {
	mu                 sync.Mutex
	cpu                float64
	level              string
	open               int
	finding, idleTitle string
	// graphAt is the time of the graph's newest column, and graphCPU its CPU
	// by age in seconds (negative: the Mac was asleep).
	// external is the external volume Loadmon names, "" when none is mounted.
	external string
	graphAt  time.Time
	graphCPU func(age float64) float64
}

func (f *fakeLoadmon) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	switch r.URL.Path {
	case "/v1/ui/status":
		volume := `"external_volume_used":null,"external_volume_name":null`
		if f.external != "" {
			volume = fmt.Sprintf(`"external_volume_used":91.6,"external_volume_name":%q`, f.external)
		}
		// external_disk_used averages in the backup volume: not to be shown.
		fmt.Fprintf(w, `{"cpu":%v,"gpu":0,"net":0.06,"disk_io":19,"mem":67.5,"mem_pressure":1,"level":%q,"incidents_open":%d,"internal_disk_used":84.2,"external_disk_used":88.1,%s}`, f.cpu, f.level, f.open, volume)
	case "/v1/pressure":
		fmt.Fprintf(w, `{"level":%q,"advice":"Hold heavy work.","cpu":{"state":"ok"},"memory":{"state":"ok"},"disk":{"state":"ok","free_bytes":239114088448,"hours_to_full":59.3}}`, f.level)
	case "/v1/workloads":
		if r.URL.Query().Get("sort") == "written" {
			fmt.Fprint(w, `{"workloads":[{"key":"svc:bullseye","title":"bullseye","cpu_cores":0.47,"written_bytes":852834185}]}`)
			return
		}
		fmt.Fprintf(w, `{"workloads":[{"key":"t3:thread:a","title":"T3 thread 1","driver":{"title":%q},"cpu_cores":2.96,"written_bytes":36130816},{"key":"svc:bullseye","title":"bullseye","cpu_cores":0.47,"written_bytes":852834185}]}`, f.idleTitle)
	case "/v1/graph":
		n, _ := strconv.Atoi(r.URL.Query().Get("columns"))
		at := f.graphAt
		if at.IsZero() {
			at = time.Now()
		}
		series := map[string][]*float64{}
		for i := range n {
			// The middle of the column, on Loadmon's log age axis.
			age := 5 * math.Exp((1-(float64(i)+0.5)/float64(n))*math.Log(604800.0/5))
			cpu := f.cpu
			if f.graphCPU != nil {
				cpu = f.graphCPU(age)
			}
			for _, name := range []string{"cpu", "gpu", "net", "disk_io", "mem"} {
				var v *float64
				if cpu >= 0 {
					v = &cpu
				}
				series[name] = append(series[name], v)
			}
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"columns": n, "newest_age": 5, "oldest_age": 604800, "ts": float64(at.UnixNano()) / 1e9, "series": series})
	case "/v1/incidents":
		if f.open == 0 {
			fmt.Fprint(w, `{"incidents":[]}`)
			return
		}
		fmt.Fprintf(w, `{"incidents":[{"id":520,"severity":"critical","rule":"orphan","opened":1797628080,"workload":"location:go-build-cache","evidence":{"finding":%q}}]}`, f.finding)
	default:
		http.NotFound(w, r)
	}
}

// The pads are told of a change only when it would show: a busy machine that
// wobbles writes nothing, and what is wrong is written at once.
func TestMachinePublisherWritesOnlyWhatShows(t *testing.T) {
	now := time.Unix(1_797_600_000, 0)
	p := newMachinePublisher("mac")
	r := machineReading{cpu: 62, mem: 67, pressure: 1, freeBytes: 239e9, level: "ok", cpuState: "ok", memState: "ok", diskState: "ok"}
	if !p.take(r, &machineLists{}, now) {
		t.Fatal("the first reading was not published")
	}
	first := p.facts.Revision
	// Every five seconds for a minute less one: the CPU wobbles by under two
	// bar steps, the drive by under 2 GiB.
	for i := 1; i < 11; i++ {
		r.cpu = 62 + float64(i%2)*6
		r.freeBytes = 239e9 - float64(i)*1e8
		if p.take(r, nil, now.Add(time.Duration(i)*5*time.Second)) {
			t.Fatalf("a wobble wrote at %d s", i*5)
		}
	}
	// A real rise waits for the interval between writes, then lands.
	r.cpu = 95
	if p.take(r, nil, now.Add(8*time.Second)) || !p.take(r, nil, now.Add(16*time.Second)) || p.facts.Metrics["cpu"] != 95 {
		t.Fatalf("a rise was not written once the interval passed: %v", p.facts.Metrics["cpu"])
	}
	// Something wrong is written at once, however recently anything was.
	r.level, r.memState, r.pressure = "critical", "critical", 4
	if !p.take(r, nil, now.Add(17*time.Second)) || p.facts.Level != "critical" || p.facts.Metrics["mem_pressure"] != 4 {
		t.Fatalf("an alarm was held back: %+v", p.facts)
	}
	if p.facts.Revision <= first {
		t.Fatal("the revision did not move")
	}
	if !p.away(now.Add(18*time.Second)) || p.away(now.Add(19*time.Second)) || p.facts.Problem != machineAway {
		t.Fatal("silence from Loadmon is written once, at once")
	}
	if !p.take(r, nil, now.Add(20*time.Second)) || p.facts.Problem != "" {
		t.Fatal("Loadmon answering again is written at once")
	}
}

func TestMachineStatusReachesThePadReplica(t *testing.T) {
	fake := &fakeLoadmon{cpu: 80, level: "ok", open: 1, finding: "It grew 43.6 GiB.", idleTitle: "Tarnby: build server", external: "Storage"}
	srv := httptest.NewServer(fake)
	defer srv.Close()
	s := openServer(t)
	l := s.openFor(t, "scratch")
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	source := newMachineSource(srv.URL)
	source.volume = func(path string) (float64, bool) {
		return 88 * (1 << 30), path == "/Volumes/Storage"
	}
	p := newMachinePublisher("mac")
	pad := clientLink(t, "CREATE TABLE topics (pk INTEGER PRIMARY KEY)", false)
	step := func(now time.Time) {
		t.Helper()
		r, err := source.reading(ctx)
		if err != nil {
			t.Fatal(err)
		}
		var lists *machineLists
		if p.listsDue(r, now) {
			if lists, err = source.lists(ctx); err != nil {
				t.Fatal(err)
			}
			if lists.history, err = source.history(ctx, machineRecentColumns); err != nil {
				t.Fatal(err)
			}
		}
		if p.take(r, lists, now) {
			s.shareMachine(p.snapshot())
		}
		directSync(t, l.chat, pad)
	}
	now := time.Now()
	step(now)
	if got := pad.column(t, "SELECT metric || '=' || CAST(value AS INTEGER) FROM machine_metric WHERE metric IN ('cpu','disk_io','net','disk_free_gib','disk_hours_to_full') ORDER BY metric"); !reflect.DeepEqual(got, []string{"cpu=80", "disk_free_gib=223", "disk_hours_to_full=59", "disk_io=20", "net=0"}) {
		t.Fatalf("metrics = %v", got)
	}
	if got := pad.column(t, "SELECT name FROM machine_workload ORDER BY workload"); !reflect.DeepEqual(got, []string{"bullseye", "Tarnby: build server"}) {
		t.Fatalf("workloads = %v", got)
	}
	if got := pad.column(t, "SELECT name || ': ' || finding FROM machine_incident"); !reflect.DeepEqual(got, []string{"go-build-cache: It grew 43.6 GiB."}) {
		t.Fatalf("incidents = %v", got)
	}

	if got := pad.scalar(t, "SELECT substr(id,8) || ' ' || summary FROM topic WHERE id LIKE 'notice:%'"); got != "loadmon/incident:520 It grew 43.6 GiB." {
		t.Fatal(got)
	}
	if got := pad.column(t, "SELECT DISTINCT seconds || ' ' || CAST(cpu AS INTEGER) FROM machine_sample ORDER BY seconds"); !reflect.DeepEqual(got, []string{"60 80", "600 80", "7200 80"}) {
		t.Fatalf("history = %v", got)
	}

	const storage = "SELECT metric || '=' || CAST(value AS INTEGER) FROM machine_metric WHERE metric LIKE 'storage%' ORDER BY metric"
	if got := pad.column(t, storage); !reflect.DeepEqual(got, []string{"storage_external=92", "storage_external_free_gib=88", "storage_internal=84"}) {
		t.Fatalf("storage = %v", got)
	}

	// The same machine five seconds on writes nothing at all.
	seq := l.chat.source.CurrentSeq()
	step(now.Add(5 * time.Second))
	if after := l.chat.source.CurrentSeq(); after != seq {
		t.Fatalf("an unchanged machine advanced the replica from %d to %d", seq, after)
	}
	// An incident closing is read and written at once.
	fake.mu.Lock()
	fake.open = 0
	fake.mu.Unlock()
	step(now.Add(10 * time.Second))
	if got := pad.column(t, "SELECT COUNT(*) FROM machine_incident"); !reflect.DeepEqual(got, []string{"0"}) {
		t.Fatalf("resolved incident stayed: %v", got)
	}
	if got := pad.scalar(t, "SELECT COUNT(*) FROM topic WHERE id LIKE 'notice:%'"); got != "0" {
		t.Fatal("closed incident still open")
	}
	// The external volume going is shown with the next write of the bars.
	fake.mu.Lock()
	fake.external = ""
	fake.mu.Unlock()
	step(now.Add(30 * time.Second))
	if got := pad.column(t, storage); !reflect.DeepEqual(got, []string{"storage_external=-1", "storage_external_free_gib=-1", "storage_internal=84"}) {
		t.Fatalf("unmounted storage = %v", got)
	}
	// The volume Loadmon names is the one asked for its free space; one that
	// will not say still shows how full it is.
	fake.mu.Lock()
	fake.external = "Vault"
	fake.mu.Unlock()
	step(now.Add(60 * time.Second))
	if got := pad.column(t, storage); !reflect.DeepEqual(got, []string{"storage_external=92", "storage_external_free_gib=-1", "storage_internal=84"}) {
		t.Fatalf("Loadmon's volume = %v", got)
	}
	// A pad opened later is brought up to date.
	later := clientLink(t, "CREATE TABLE topics (pk INTEGER PRIMARY KEY)", false)
	directSync(t, s.openFor(t, "second").chat, later)
	if got := later.column(t, "SELECT level FROM machine_status"); !reflect.DeepEqual(got, []string{"ok"}) {
		t.Fatalf("late pad = %v", got)
	}
}

// Loadmon going away is said, and the last known numbers stay.
func TestCollectMachineSaysWhenLoadmonIsAway(t *testing.T) {
	fake := &fakeLoadmon{cpu: 50, level: "ok"}
	srv := httptest.NewServer(fake)
	got := make(chan machineFacts, 8)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go collectMachine(ctx, srv.URL, func(f machineFacts) { got <- f })
	first := <-got
	if first.Problem != "" || first.Metrics["cpu"] != 50 || len(first.Samples) == 0 {
		t.Fatalf("first = %+v", first)
	}
	srv.Close()
	select {
	case f := <-got:
		if !strings.Contains(f.Problem, "Loadmon") || f.Metrics["cpu"] != 50 {
			t.Fatalf("away = %+v", f)
		}
	case <-time.After(2 * machinePoll):
		t.Fatal("nothing said when Loadmon stopped answering")
	}
}

// Loadmon's log-age graph becomes intervals fixed in time: finished ones
// only, none for time the Mac was asleep, and never changed once held.
func TestMachineHistoryIsFinishedIntervals(t *testing.T) {
	at := time.Unix(1_797_600_030, 0)
	fake := &fakeLoadmon{graphAt: at, graphCPU: func(age float64) float64 {
		switch {
		case age < 3600:
			return 30
		case age > 2*86400 && age < 3*86400:
			return -1
		}
		return 70
	}}
	srv := httptest.NewServer(fake)
	defer srv.Close()
	read, err := newMachineSource(srv.URL).history(context.Background(), machineBackfillColumns)
	if err != nil {
		t.Fatal(err)
	}
	count := map[int64]int{}
	for _, s := range read {
		count[s.Seconds]++
		if s.Start%s.Seconds != 0 || s.Start+s.Seconds > at.Unix()-5 {
			t.Fatalf("an unfinished or unaligned interval: %+v", s)
		}
		age := at.Unix() - s.Start - s.Seconds/2
		want := 70.0
		if age < 3000 {
			want = 30
		}
		if (age < 3000 || age > 4200) && s.CPU != want {
			t.Fatalf("an interval %d s old reads %v, not %v", age, s.CPU, want)
		}
		if age > 2*86400+7200 && age < 3*86400-7200 {
			t.Fatalf("an interval for time the Mac was asleep: %+v", s)
		}
	}
	// A week at three grains: an hour of minutes, a day of ten minutes, and
	// two-hour ones less the day asleep.
	if count[60] < 59 || count[60] > 61 || count[600] < 143 || count[600] > 145 || count[7200] < 70 || count[7200] > 74 {
		t.Fatalf("intervals = %v", count)
	}

	held, changed := mergeHistory(nil, read, at)
	if !changed || len(held) != len(read) {
		t.Fatalf("first merge held %d of %d", len(held), len(read))
	}
	again := slices.Clone(read)
	again[0].CPU++
	if same, changed := mergeHistory(held, again, at); changed || same[0].CPU != read[0].CPU {
		t.Fatal("an interval already held was rewritten")
	}
	aged, changed := mergeHistory(held, nil, at.Add(30*time.Minute))
	if !changed || len(aged) >= len(held) || len(held) != len(read) {
		t.Fatalf("aged out: %d of %d", len(aged), len(held))
	}
}

// A folder is not a volume, mounted or not.
func TestVolumeFreeWantsAMountPoint(t *testing.T) {
	if _, ok := volumeFree(t.TempDir()); ok {
		t.Fatal("a plain folder read as a volume")
	}
	if _, ok := volumeFree("/Volumes/no such volume"); ok {
		t.Fatal("a missing path read as a volume")
	}
}

func TestMachineFindingsNamePathsFromHome(t *testing.T) {
	t.Setenv("HOME", "/Users/o")
	got := homePaths("Grew: /System/Volumes/Data/Users/o/Library/Caches/go-build/ef and /Users/o/work (+1 GiB).")
	if want := "Grew: ~/Library/Caches/go-build/ef and ~/work (+1 GiB)."; got != want {
		t.Fatalf("got %q, want %q", got, want)
	}
}

func TestIncompleteIncidentListCannotClearNotices(t *testing.T) {
	for _, body := range []string{`{"truncated":true,"incidents":[]}`, `{}`} {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path == "/v1/incidents" {
				fmt.Fprint(w, body)
			} else {
				fmt.Fprint(w, `{"workloads":[]}`)
			}
		}))
		_, err := newMachineSource(srv.URL).lists(t.Context())
		srv.Close()
		if err == nil || !strings.Contains(err.Error(), "incomplete open incident list") {
			t.Fatalf("with %s got %v", body, err)
		}
	}
}
