// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0

package service

// Loadmon's live status of this Mac (loadmon 🎯T99) reaches the pads as rows
// of each chat database: machine_status, machine_metric, machine_workload,
// machine_incident and machine_sample (machinehistory.go), all keyed by stable
// identity. The pads draw them; nothing is asked of Loadmon by a pad.
//
// A row is written only for a change the widget would show, rounded to what it
// shows, so a machine that is merely busy does not wake the pads all day: the
// bars at most every machineBarsEvery, the panel's lists at most every
// machineListsEvery. A change that says something is wrong (a level, a
// pressure, an incident opening or closing, Loadmon not answering) is written
// at once.

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"math"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/marcelocantos/sqlpipe/go/sqlpipe"
)

const (
	machineURL = "http://127.0.0.1:18746"
	// Loadmon samples every five seconds, as its own menu bar does.
	machinePoll       = 5 * time.Second
	machineTimeout    = 4 * time.Second
	machineBarsEvery  = 15 * time.Second
	machineListsEvery = time.Minute
	// A bar that drifted by less than a step is brought up to date after
	// this long, so a slow change is not shown stale for ever.
	machineDriftAfter = time.Minute
	// The panel's top lists: how far back, and how many rows.
	machineWindow    = 600
	machineTop       = 5
	machineIncidents = 1000 // Loadmon's maxIncidentLimit. A partial list cannot establish closure.
	machineMaxBytes  = 4 << 20
)

const machineAway = "Loadmon isn't answering."

// externalIOUnknown is the published disk_io_external of a Loadmon that does
// not report external disk I/O. The pad then draws one bar, as before.
const externalIOUnknown float64 = -2

// machineReading is one poll of Loadmon.
type machineReading struct {
	cpu, gpu, net, diskIO float64
	// externalIO is the external disks' busy share, in percent. It is nil
	// when none is mounted, and externalIOKnown is false when Loadmon is too
	// old to say (it carries no such field).
	externalIO         *float64
	externalIOKnown    bool
	mem                float64
	pressure           int
	freeBytes          float64
	hoursToFull        *float64
	level              string
	cpuState, memState string
	diskState          string
	advice             string
	incidentsOpen      int
	// How full the drives are, in percent; nil when not known, and for the
	// external one when none is mounted.
	internalUsed, externalUsed *float64
	externalFree               *float64 // bytes
}

type machineWorkload struct {
	Key     string
	Name    string
	Cores   float64
	Written float64
}

type machineIncident struct {
	ID       int64
	Severity string
	Rule     string
	Opened   int64
	Name     string
	Finding  string
}

// machineFacts is what the pads hold: the published form of the readings.
type machineFacts struct {
	Machine   string
	Revision  int64
	Level     string
	CPUState  string
	MemState  string
	DiskState string
	Advice    string
	Problem   string
	Since     int64
	Metrics   map[string]float64
	Workloads []machineWorkload
	Incidents []machineIncident
	// Listed says the lists above have been read, even if both are empty.
	Listed bool
	// Samples is the week's history (machinehistory.go), held sorted.
	Samples []machineSample
}

type machineLists struct {
	workloads []machineWorkload
	incidents []machineIncident
	// history is nil when it was not read.
	history machineHistory
}

// machinePublisher decides what the pads are told, and when.
type machinePublisher struct {
	facts machineFacts
	// When each metric, the set of bars and the lists were last written.
	metricAt      map[string]time.Time
	barsAt        time.Time
	listsAt       time.Time
	incidentsOpen int
}

func newMachinePublisher(machine string) *machinePublisher {
	return &machinePublisher{facts: machineFacts{Machine: machine, Metrics: map[string]float64{}}, metricAt: map[string]time.Time{}, incidentsOpen: -1}
}

// listsDue says whether the panel's lists are worth reading again.
func (p *machinePublisher) listsDue(r machineReading, now time.Time) bool {
	return p.listsAt.IsZero() || now.Sub(p.listsAt) >= machineListsEvery || r.incidentsOpen != p.incidentsOpen
}

// barValue is a percentage as a bar shows it: to the nearest five, and never
// empty while there is anything at all.
func barValue(v float64) float64 {
	if v < 0.5 {
		return 0
	}
	return math.Max(5, math.Min(100, math.Round(v/5)*5))
}

// twoFigures keeps two significant figures.
func twoFigures(v float64) float64 {
	if v <= 0 {
		return 0
	}
	step := math.Pow(10, math.Floor(math.Log10(v))-1)
	return math.Round(v/step) * step
}

func (r machineReading) metrics() map[string]float64 {
	hours := -1.0
	// A drive not filling has no horizon; more than a month is no news.
	if r.hoursToFull != nil && *r.hoursToFull >= 0 && *r.hoursToFull < 24*30 {
		hours = twoFigures(*r.hoursToFull)
	}
	// externalIOUnknown marks an external disk I/O that Loadmon does not
	// report at all, as opposed to -1: nothing external is mounted.
	externalIO := externalIOUnknown
	if r.externalIOKnown {
		externalIO = -1
		if r.externalIO != nil {
			externalIO = barValue(*r.externalIO)
		}
	}
	// -1: no reading (and no external volume mounted).
	whole := func(v *float64) float64 {
		if v == nil {
			return -1
		}
		return math.Round(math.Max(0, math.Min(100, *v)))
	}
	externalFree := -1.0
	if r.externalFree != nil {
		externalFree = math.Round(*r.externalFree / (1 << 30))
	}
	return map[string]float64{
		"storage_internal":          whole(r.internalUsed),
		"storage_external":          whole(r.externalUsed),
		"storage_external_free_gib": externalFree,
		"cpu":                       barValue(r.cpu),
		"gpu":                       barValue(r.gpu),
		"net":                       barValue(r.net),
		"disk_io":                   barValue(r.diskIO),
		"disk_io_external":          externalIO,
		"mem":                       barValue(r.mem),
		"mem_pressure":              float64(r.pressure),
		"disk_free_gib":             math.Round(r.freeBytes / (1 << 30)),
		"disk_hours_to_full":        hours,
	}
}

// moved says whether a metric's new reading is one the owner would see beside
// what is shown. A bar is compared unrounded, so a reading wobbling across a
// rounding boundary is not a move.
func moved(name string, old, next float64) bool {
	switch name {
	case "storage_internal", "storage_external":
		// A volume coming or going shows at once; a fill, by the percent.
		return (old < 0) != (next < 0) || math.Abs(next-old) >= 2
	case "storage_external_free_gib":
		return (old < 0) != (next < 0) || math.Abs(next-old) >= 2
	case "disk_io_external":
		// Coming, going or being unknown shows at once; a level, as any bar.
		if old < 0 || next < 0 {
			return old != next
		}
		return math.Abs(next-old) >= 10
	case "disk_free_gib":
		return math.Abs(next-old) >= 2
	case "disk_hours_to_full":
		if (old < 0) != (next < 0) {
			return true
		}
		return math.Abs(next-old) > 0.2*math.Max(old, 1)
	default:
		return math.Abs(next-old) >= 10
	}
}

// take folds one reading (and the lists, when they were read) into the facts
// and reports whether anything the pads hold changed.
func (p *machinePublisher) take(r machineReading, lists *machineLists, now time.Time) bool {
	f := &p.facts
	changed := false
	set := func(name string, v float64) {
		if old, ok := f.Metrics[name]; !ok || old != v {
			f.Metrics[name] = v
			changed = true
		}
		p.metricAt[name] = now
	}
	alarm := f.Problem != "" || f.Level != r.level || f.CPUState != r.cpuState || f.MemState != r.memState || f.DiskState != r.diskState
	next := r.metrics()
	if old, ok := f.Metrics["mem_pressure"]; ok && old != next["mem_pressure"] {
		alarm = true
	}
	due := alarm || p.barsAt.IsZero()
	if !due && now.Sub(p.barsAt) >= machineBarsEvery {
		raw := map[string]float64{"cpu": r.cpu, "gpu": r.gpu, "net": r.net, "disk_io": r.diskIO, "mem": r.mem}
		for name, v := range next {
			old := f.Metrics[name]
			reading := v
			if percent, ok := raw[name]; ok {
				reading = percent
			}
			if moved(name, old, reading) || (v != old && now.Sub(p.metricAt[name]) >= machineDriftAfter) {
				due = true
				break
			}
		}
	}
	if due {
		for name, v := range next {
			set(name, v)
		}
		p.barsAt = now
	}
	if alarm {
		f.Level, f.CPUState, f.MemState, f.DiskState = r.level, r.cpuState, r.memState, r.diskState
		f.Problem, f.Since = "", 0
		changed = true
	}
	advice := r.advice
	if r.level == "ok" {
		advice = ""
	}
	// The advice carries numbers that move every sample; it is rewritten
	// with the bars.
	if due && f.Advice != advice {
		f.Advice = advice
		changed = true
	}
	if lists != nil {
		p.listsAt, p.incidentsOpen = now, r.incidentsOpen
		if !f.Listed {
			f.Listed, changed = true, true
		}
		if !slices.Equal(f.Workloads, lists.workloads) {
			f.Workloads, changed = lists.workloads, true
		}
		if !slices.Equal(f.Incidents, lists.incidents) {
			f.Incidents, changed = lists.incidents, true
		}
		if samples, grew := mergeHistory(f.Samples, lists.history, now); grew {
			f.Samples, changed = samples, true
		}
	}
	if changed {
		f.Revision = max(f.Revision+1, now.UnixMilli())
	}
	return changed
}

// away records that Loadmon did not answer. The last known values stay.
func (p *machinePublisher) away(now time.Time) bool {
	if p.facts.Problem != "" {
		return false
	}
	p.facts.Problem, p.facts.Since = machineAway, now.UnixMilli()
	p.facts.Revision = max(p.facts.Revision+1, now.UnixMilli())
	return true
}

func (p *machinePublisher) snapshot() machineFacts {
	f := p.facts
	f.Metrics = make(map[string]float64, len(p.facts.Metrics))
	for k, v := range p.facts.Metrics {
		f.Metrics[k] = v
	}
	f.Workloads = slices.Clone(f.Workloads)
	f.Incidents = slices.Clone(f.Incidents)
	return f
}

type machineSource struct {
	base   string
	client *http.Client
	// volume reads the free bytes of the volume mounted at a path (volumeFree).
	volume func(path string) (free float64, ok bool)
}

func newMachineSource(base string) machineSource {
	return machineSource{base: base, volume: volumeFree, client: &http.Client{
		Timeout: machineTimeout,
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}}
}

func (s machineSource) get(ctx context.Context, path string, into any) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, s.base+path, nil)
	if err != nil {
		return err
	}
	resp, err := s.client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("loadmon %s returned HTTP %d", path, resp.StatusCode)
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, machineMaxBytes+1))
	if err != nil {
		return err
	}
	if len(body) > machineMaxBytes {
		return fmt.Errorf("loadmon %s: response is too large", path)
	}
	if err := json.Unmarshal(body, into); err != nil {
		return fmt.Errorf("loadmon %s: %w", path, err)
	}
	return nil
}

func (s machineSource) reading(ctx context.Context) (machineReading, error) {
	var status struct {
		CPU    *float64 `json:"cpu"`
		GPU    float64  `json:"gpu"`
		Net    float64  `json:"net"`
		DiskIO float64  `json:"disk_io"`
		// The external disks together; null when none is mounted, and the
		// field itself absent from a Loadmon from before the split.
		ExternalIO json.RawMessage `json:"external_disk_io"`
		Mem        float64         `json:"mem"`
		Pressure   int             `json:"mem_pressure"`
		Level      string          `json:"level"`
		Open       int             `json:"incidents_open"`
		Internal   *float64        `json:"internal_disk_used"`
		// The fullest external volume other than a backup one, as
		// Loadmon's menu bar shows it; null when none is mounted.
		External     *float64 `json:"external_volume_used"`
		ExternalName string   `json:"external_volume_name"`
	}
	var pressure struct {
		Level  string `json:"level"`
		Advice string `json:"advice"`
		CPU    struct {
			State string `json:"state"`
		} `json:"cpu"`
		Memory struct {
			State string `json:"state"`
		} `json:"memory"`
		Disk struct {
			State string   `json:"state"`
			Free  float64  `json:"free_bytes"`
			Hours *float64 `json:"hours_to_full"`
		} `json:"disk"`
	}
	if err := s.get(ctx, "/v1/ui/status", &status); err != nil {
		return machineReading{}, err
	}
	if status.CPU == nil {
		return machineReading{}, fmt.Errorf("loadmon status carries no readings")
	}
	if err := s.get(ctx, "/v1/pressure", &pressure); err != nil {
		return machineReading{}, err
	}
	level := pressure.Level
	if level == "" {
		level = status.Level
	}
	var externalFree *float64
	if status.External != nil && status.ExternalName != "" {
		if free, ok := s.volume(filepath.Join("/Volumes", filepath.Base(status.ExternalName))); ok {
			externalFree = &free
		}
	}
	var externalIO *float64
	externalIOKnown := len(status.ExternalIO) > 0
	if externalIOKnown && string(status.ExternalIO) != "null" {
		var v float64
		if err := json.Unmarshal(status.ExternalIO, &v); err != nil {
			return machineReading{}, fmt.Errorf("loadmon external_disk_io: %w", err)
		}
		externalIO = &v
	}
	return machineReading{
		externalIO: externalIO, externalIOKnown: externalIOKnown,
		internalUsed: status.Internal, externalUsed: status.External, externalFree: externalFree,
		cpu: *status.CPU, gpu: status.GPU, net: status.Net, diskIO: status.DiskIO,
		mem: status.Mem, pressure: status.Pressure,
		freeBytes: pressure.Disk.Free, hoursToFull: pressure.Disk.Hours,
		level: level, cpuState: pressure.CPU.State, memState: pressure.Memory.State, diskState: pressure.Disk.State,
		advice: pressure.Advice, incidentsOpen: status.Open,
	}, nil
}

type loadmonWorkload struct {
	Key    string  `json:"key"`
	Title  string  `json:"title"`
	Cores  float64 `json:"cpu_cores"`
	Wrote  float64 `json:"written_bytes"`
	Driver *struct {
		Title string `json:"title"`
	} `json:"driver"`
}

func (w loadmonWorkload) name() string {
	if w.Driver != nil && w.Driver.Title != "" {
		return w.Driver.Title
	}
	if w.Title != "" {
		return w.Title
	}
	return workloadKeyName(w.Key)
}

// workloadKeyName names a workload from its key alone, for an incident whose
// workload is no longer in the window: app:Parallels_Desktop, location:x,
// project:/a/b, t3:thread:….
func workloadKeyName(key string) string {
	kind, rest, _ := strings.Cut(key, ":")
	if text, err := url.PathUnescape(rest); err == nil {
		rest = text
	}
	if kind == "t3" {
		return "A T3 thread"
	}
	if i := strings.LastIndex(rest, "/"); i >= 0 && i+1 < len(rest) {
		rest = rest[i+1:]
	}
	if rest == "" {
		return key
	}
	return strings.ReplaceAll(rest, "_", " ")
}

func coresShown(v float64) float64 {
	if v < 1 {
		return math.Round(v*10) / 10
	}
	return math.Round(v*2) / 2
}

// lists reads the panel's top workloads and open incidents.
func (s machineSource) lists(ctx context.Context) (*machineLists, error) {
	type reply struct {
		Workloads []loadmonWorkload `json:"workloads"`
	}
	var byCPU, byWrites, all reply
	if err := s.get(ctx, fmt.Sprintf("/v1/workloads?window=%d&sort=cpu&limit=%d", machineWindow, machineTop), &byCPU); err != nil {
		return nil, err
	}
	if err := s.get(ctx, fmt.Sprintf("/v1/workloads?window=%d&sort=written&limit=%d", machineWindow, machineTop), &byWrites); err != nil {
		return nil, err
	}
	var incidents struct {
		Truncated bool
		Incidents []struct {
			ID       int64   `json:"id"`
			Severity string  `json:"severity"`
			Rule     string  `json:"rule"`
			Opened   float64 `json:"opened"`
			Workload string  `json:"workload"`
			Evidence struct {
				Finding string `json:"finding"`
			} `json:"evidence"`
		} `json:"incidents"`
	}
	if err := s.get(ctx, fmt.Sprintf("/v1/incidents?state=open&limit=%d", machineIncidents), &incidents); err != nil {
		return nil, err
	}
	if incidents.Truncated || incidents.Incidents == nil {
		return nil, fmt.Errorf("incomplete open incident list from Loadmon")
	}
	if len(incidents.Incidents) > 0 {
		// Names for the incidents' workloads, over the longest window.
		if err := s.get(ctx, "/v1/workloads?window=3600&sort=cpu&limit=200", &all); err != nil {
			return nil, err
		}
	}
	out := &machineLists{}
	seen := map[string]bool{}
	for _, w := range append(slices.Clone(byCPU.Workloads), byWrites.Workloads...) {
		if w.Key == "" || seen[w.Key] {
			continue
		}
		seen[w.Key] = true
		out.workloads = append(out.workloads, machineWorkload{Key: w.Key, Name: w.name(), Cores: coresShown(w.Cores), Written: twoFigures(w.Wrote)})
	}
	slices.SortFunc(out.workloads, func(a, b machineWorkload) int { return strings.Compare(a.Key, b.Key) })
	names := map[string]string{}
	for _, list := range [][]loadmonWorkload{all.Workloads, byCPU.Workloads, byWrites.Workloads} {
		for _, w := range list {
			names[w.Key] = w.name()
		}
	}
	for _, i := range incidents.Incidents {
		name := names[i.Workload]
		if name == "" {
			name = workloadKeyName(i.Workload)
		}
		out.incidents = append(out.incidents, machineIncident{ID: i.ID, Severity: i.Severity, Rule: i.Rule,
			Opened: int64(i.Opened) * 1000, Name: name, Finding: homePaths(i.Evidence.Finding)})
	}
	slices.SortFunc(out.incidents, func(a, b machineIncident) int { return int(b.ID - a.ID) })
	return out, nil
}

// homePaths writes the owner's folders as they are read, from ~: Loadmon's
// findings name directories by the data volume's full path, which on a pad is
// mostly prefix.
func homePaths(text string) string {
	home, err := os.UserHomeDir()
	if err != nil || len(home) < 2 {
		return text
	}
	return strings.ReplaceAll(strings.ReplaceAll(text, "/System/Volumes/Data"+home, "~"), home, "~")
}

// machineName is this Mac's stable key in the rows.
func machineName() string {
	name, err := os.Hostname()
	name = strings.ToLower(strings.TrimSuffix(name, ".local"))
	if err != nil || name == "" {
		return "mac"
	}
	return name
}

// collectMachine polls Loadmon until ctx ends and shares the facts each time
// they change.
func collectMachine(ctx context.Context, base string, share func(machineFacts)) {
	source := newMachineSource(base)
	p := newMachinePublisher(machineName())
	timer := time.NewTicker(machinePoll)
	defer timer.Stop()
	listsFailed, historyFailed := false, false
	var historyAt time.Time
	for {
		reading, err := source.reading(ctx)
		if ctx.Err() != nil {
			return
		}
		changed := false
		if err != nil {
			if changed = p.away(time.Now()); changed {
				log.Printf("machine status: %v", err)
			}
		} else {
			var lists *machineLists
			if p.listsDue(reading, time.Now()) {
				lists, err = source.lists(ctx)
				if ctx.Err() != nil {
					return
				}
				// The bars go on without the lists; the panel keeps what it had.
				if err != nil {
					if !listsFailed {
						log.Printf("machine status lists: %v", err)
					}
					lists = nil
				}
				listsFailed = err != nil
				// The chart's history rides the lists' write, so it wakes
				// the pads no more often.
				if now := time.Now(); lists != nil {
					columns := machineRecentColumns
					if historyAt.IsZero() || now.Sub(historyAt) > machineHistoryGap {
						columns = machineBackfillColumns
					}
					lists.history, err = source.history(ctx, columns)
					if ctx.Err() != nil {
						return
					}
					if err == nil {
						historyAt = now
					} else if !historyFailed {
						log.Printf("machine history: %v", err)
					}
					historyFailed = err != nil
				}
			}
			changed = p.take(reading, lists, time.Now())
		}
		if changed {
			share(p.snapshot())
		}
		select {
		case <-ctx.Done():
			return
		case <-timer.C:
		}
	}
}

// UseMachine starts the Loadmon collector for the private service.
func (s *Server) UseMachine(ctx context.Context) {
	go collectMachine(ctx, machineURL, s.shareMachine)
}

// UseMachine starts the same collector for a lab session, reading Loadmon on
// the given loopback port (0: the Mac's own). It only ever reads.
func (l *session) UseMachine(ctx context.Context, port int) {
	base := machineURL
	if port != 0 {
		base = fmt.Sprintf("http://127.0.0.1:%d", port)
	}
	go collectMachine(ctx, base, func(f machineFacts) {
		l.mu.Lock()
		defer l.mu.Unlock()
		if err := l.writeMachine(f); err != nil {
			log.Printf("share machine status: %v", err)
		}
	})
}

func (f machineFacts) publishIncidents(feed *topicFeed) error {
	if !f.Listed || feed == nil {
		return nil
	}
	items := map[string]contextTopic{}
	for _, i := range f.Incidents {
		if i.Severity != "critical" {
			continue
		}
		key := fmt.Sprintf("incident:%d", i.ID)
		items["notice:loadmon/"+key] = toolTopic(NoticeChange{Source: "loadmon", Key: key, Title: i.Name + " · " + strings.ReplaceAll(i.Rule, "_", " "), Body: i.Finding, Severity: i.Severity, Action: "machine", Kind: noticeState, Revision: i.Rule}, i.Opened)
	}
	return feed.replaceContext("notice:loadmon/", true, items)
}

func (s *Server) shareMachine(f machineFacts) {
	if err := f.publishIncidents(s.topics); err != nil {
		log.Printf("incident topics: %v", err)
	}
	s.mu.Lock()
	s.machine = f
	s.mu.Unlock()
	for l := range s.eachOpenSession() { // l.mu held, session open
		err := l.writeMachine(f)
		if err != nil {
			log.Printf("share machine status: %v", err)
		}
	}
}

// writeMachine is called under the session lock or before the session opens.
func (l *session) writeMachine(f machineFacts) error {
	if l.closed || l.chat == nil || f.Machine == "" || l.machineWritten == f.Revision || !l.hasTable(l.chat, "machine_status") {
		return nil
	}
	if l.user == nil {
		if err := f.publishIncidents(l.feed); err != nil {
			return err
		}
	}
	if err := l.projectTopics(); err != nil {
		return err
	}
	err := l.chat.dashboard(func(tx *sqlpipe.Tx) error { return writeMachineFacts(tx, f) })
	if err == nil {
		l.machineWritten = f.Revision
	}
	return err
}

func writeMachineFacts(tx *sqlpipe.Tx, f machineFacts) error {
	if err := tx.Exec(`INSERT INTO machine_status (machine, revision, level, cpu_state, memory_state, disk_state, advice, problem, problem_since)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(machine) DO UPDATE SET
			(revision, level, cpu_state, memory_state, disk_state, advice, problem, problem_since) =
			(excluded.revision, excluded.level, excluded.cpu_state, excluded.memory_state, excluded.disk_state, excluded.advice, excluded.problem, excluded.problem_since)
		WHERE revision <> excluded.revision`,
		f.Machine, f.Revision, f.Level, f.CPUState, f.MemState, f.DiskState, f.Advice, f.Problem, f.Since); err != nil {
		return err
	}
	// Only this Mac reports for now; a renamed Mac leaves no ghost behind.
	for _, table := range []string{"machine_status", "machine_metric", "machine_workload", "machine_incident", "machine_sample"} {
		if err := tx.Exec("DELETE FROM "+table+" WHERE machine <> ?", f.Machine); err != nil {
			return err
		}
	}
	for name, value := range f.Metrics {
		if err := tx.Exec(`INSERT INTO machine_metric (machine, metric, value) VALUES (?, ?, ?)
			ON CONFLICT(machine, metric) DO UPDATE SET value = excluded.value WHERE value <> excluded.value`,
			f.Machine, name, value); err != nil {
			return err
		}
	}
	if err := writeMachineSamples(tx, f.Machine, f.Samples); err != nil {
		return err
	}
	// A session that has not heard the lists yet must not clear what it
	// already holds with nothing.
	if f.Listed {
		keys := make([]string, 0, len(f.Workloads))
		for _, w := range f.Workloads {
			keys = append(keys, w.Key)
			if err := tx.Exec(`INSERT INTO machine_workload (machine, workload, name, cpu_cores, written_bytes) VALUES (?, ?, ?, ?, ?)
				ON CONFLICT(machine, workload) DO UPDATE SET
					(name, cpu_cores, written_bytes) = (excluded.name, excluded.cpu_cores, excluded.written_bytes)
				WHERE (name, cpu_cores, written_bytes) IS NOT (excluded.name, excluded.cpu_cores, excluded.written_bytes)`,
				f.Machine, w.Key, w.Name, w.Cores, w.Written); err != nil {
				return err
			}
		}
		ids := make([]int64, 0, len(f.Incidents))
		for _, i := range f.Incidents {
			ids = append(ids, i.ID)
			if err := tx.Exec(`INSERT INTO machine_incident (machine, incident, severity, rule, opened, name, finding) VALUES (?, ?, ?, ?, ?, ?, ?)
				ON CONFLICT(machine, incident) DO UPDATE SET
					(severity, rule, opened, name, finding) = (excluded.severity, excluded.rule, excluded.opened, excluded.name, excluded.finding)
				WHERE (severity, rule, opened, name, finding) IS NOT (excluded.severity, excluded.rule, excluded.opened, excluded.name, excluded.finding)`,
				f.Machine, i.ID, i.Severity, i.Rule, i.Opened, i.Name, i.Finding); err != nil {
				return err
			}
		}
		// Strings and integers only, so encoding cannot fail.
		keyList, _ := json.Marshal(keys)
		idList, _ := json.Marshal(ids)
		if err := tx.Exec("DELETE FROM machine_workload WHERE workload NOT IN (SELECT value FROM json_each(?))", string(keyList)); err != nil {
			return err
		}
		if err := tx.Exec("DELETE FROM machine_incident WHERE incident NOT IN (SELECT value FROM json_each(?))", string(idList)); err != nil {
			return err
		}

	}
	return nil
}

// writeMachineSamples adds the intervals a chat lacks and drops those older
// than the oldest held of their length.
func writeMachineSamples(tx *sqlpipe.Tx, machine string, samples []machineSample) error {
	if len(samples) == 0 {
		return nil
	}
	rows := make([][10]float64, len(samples))
	oldest := map[int64]int64{}
	for i, s := range samples {
		rows[i] = [10]float64{float64(s.Start), float64(s.Seconds), s.CPU, s.GPU, s.Net, s.DiskIO, s.Mem, s.DiskIOExt, s.StorageInt, s.StorageExt}
		if at, ok := oldest[s.Seconds]; !ok || s.Start < at {
			oldest[s.Seconds] = s.Start
		}
	}
	// Finite numbers only, so encoding cannot fail.
	list, _ := json.Marshal(rows)
	// A row held from before a series was kept is given its figure.
	if err := tx.Exec(`INSERT INTO machine_sample (machine, start, seconds, cpu, gpu, net, disk_io, mem, disk_io_external, storage_internal, storage_external)
		SELECT ?, CAST(json_extract(value, '$[0]') AS INTEGER), CAST(json_extract(value, '$[1]') AS INTEGER),
			json_extract(value, '$[2]'), json_extract(value, '$[3]'), json_extract(value, '$[4]'),
			json_extract(value, '$[5]'), json_extract(value, '$[6]'), json_extract(value, '$[7]'),
			json_extract(value, '$[8]'), json_extract(value, '$[9]')
		FROM json_each(?) WHERE true
		ON CONFLICT(machine, start, seconds) DO UPDATE SET
			disk_io_external = CASE WHEN disk_io_external < 0 THEN excluded.disk_io_external ELSE disk_io_external END,
			storage_internal = CASE WHEN storage_internal < 0 THEN excluded.storage_internal ELSE storage_internal END,
			storage_external = CASE WHEN storage_external < 0 THEN excluded.storage_external ELSE storage_external END
		WHERE (disk_io_external < 0 AND excluded.disk_io_external >= 0)
			OR (storage_internal < 0 AND excluded.storage_internal >= 0)
			OR (storage_external < 0 AND excluded.storage_external >= 0)`, machine, string(list)); err != nil {
		return err
	}
	for seconds, start := range oldest {
		if err := tx.Exec("DELETE FROM machine_sample WHERE seconds = ? AND start < ?", seconds, start); err != nil {
			return err
		}
	}
	return nil
}
