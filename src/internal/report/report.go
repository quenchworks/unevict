// Package report keeps a sliding window of each workload's ephemeral-storage samples and evictions and
// turns it into a StorageReport status. It holds no client: the operator feeds it and writes the result.
package report

import (
	"fmt"
	"sort"
	"strings"
	"time"

	v1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"

	api "github.com/quenchworks/unevict/src/api/v1alpha1"
	"github.com/quenchworks/unevict/src/internal/eviction"
	"github.com/quenchworks/unevict/src/internal/judge"
	"github.com/quenchworks/unevict/src/internal/raise"
	"github.com/quenchworks/unevict/src/internal/stats"
)

// Config is the judgement the operator's flags set.
type Config struct {
	Span      time.Duration // how much history counts
	Threshold float64       // share of a limit that counts as close to eviction
	Factor    float64       // raise.Bytes factor
	Headroom  float64       // raise.Bytes headroom
	Max       uint64        // cap on a suggested value, 0 for none
}

type sample struct {
	at                    time.Time
	check                 judge.Check
	rootfs, logs, volumes uint64
}

type evicted struct {
	at  time.Time
	uid string
	ev  eviction.Eviction
}

// Window is every workload's history, keyed by the caller (namespace/kind/name).
type Window struct {
	cfg       Config
	samples   map[string][]sample
	evictions map[string][]evicted
}

func New(cfg Config) *Window {
	return &Window{cfg: cfg, samples: map[string][]sample{}, evictions: map[string][]evicted{}}
}

// Observe records one pod's use against every limit the kubelet checks on it.
func (w *Window) Observe(now time.Time, key string, pod *v1.Pod, use stats.Pod, dedicatedImageFs bool) {
	var rootfs, logs uint64
	byName := map[string]stats.Container{}
	for _, c := range use.Containers {
		byName[c.Name] = c
		if !dedicatedImageFs {
			rootfs += c.Rootfs
		}
		logs += c.Logs
	}
	for _, ck := range judge.Checks(pod, use, dedicatedImageFs) {
		s := sample{at: now, check: ck}
		switch ck.Kind {
		case eviction.EmptyDir:
			s.volumes = ck.Used
		case eviction.Pod:
			s.rootfs, s.logs = rootfs, logs
			if ck.Used > rootfs+logs {
				s.volumes = ck.Used - rootfs - logs
			}
		case eviction.Container:
			s.logs = byName[ck.Name].Logs
			if !dedicatedImageFs {
				s.rootfs = byName[ck.Name].Rootfs
			}
		}
		w.samples[key] = append(w.samples[key], s)
	}
}

// Evicted records a pod the kubelet evicted; the same pod seen again is counted once.
func (w *Window) Evicted(now time.Time, key, podUID string, ev eviction.Eviction) {
	for _, e := range w.evictions[key] {
		if e.uid == podUID {
			return
		}
	}
	w.evictions[key] = append(w.evictions[key], evicted{at: now, uid: podUID, ev: ev})
}

func (w *Window) prune(now time.Time, key string) {
	cut := now.Add(-w.cfg.Span)
	s := w.samples[key][:0]
	for _, x := range w.samples[key] {
		if x.at.After(cut) {
			s = append(s, x)
		}
	}
	w.samples[key] = s
	e := w.evictions[key][:0]
	for _, x := range w.evictions[key] {
		if x.at.After(cut) {
			e = append(e, x)
		}
	}
	w.evictions[key] = e
}

var order = map[string]int{string(eviction.EmptyDir): 0, string(eviction.Pod): 1, string(eviction.Container): 2}

// Status is the workload's report as of now. ref names the workload; the window is pruned first.
func (w *Window) Status(now time.Time, key string, ref api.WorkloadRef) api.StorageReportStatus {
	return w.StatusAt(now, key, ref, nil)
}

// StatusAt is Status counting only pods whose own limit was at least the one in limits (judge.Limits of the
// pod template). A rollout keeps old pods running, and even recreates them, after a raise; their evictions
// say nothing about the new limit.
func (w *Window) StatusAt(now time.Time, key string, ref api.WorkloadRef, limits map[judge.Check]uint64) api.StorageReportStatus {
	w.prune(now, key)
	checks := map[string]*api.Check{}
	get := func(kind eviction.Kind, name string) *api.Check {
		k := string(kind) + "/" + name
		if checks[k] == nil {
			checks[k] = &api.Check{Kind: string(kind), Name: name}
		}
		return checks[k]
	}
	for _, s := range w.samples[key] {
		if s.check.Limit < limits[judge.Check{Kind: s.check.Kind, Name: s.check.Name}] {
			continue
		}
		c := get(s.check.Kind, s.check.Name)
		c.LimitBytes = int64(s.check.Limit) // samples are in time order: the latest limit wins
		if int64(s.check.Used) >= c.PeakBytes {
			c.PeakBytes, c.RootfsBytes, c.LogsBytes, c.VolumeBytes = int64(s.check.Used), int64(s.rootfs), int64(s.logs), int64(s.volumes)
		}
	}
	st := api.StorageReportStatus{Workload: ref, Window: w.cfg.Span.String(), Updated: now.UTC().Format(time.RFC3339)}
	for _, e := range w.evictions[key] {
		if q, err := resource.ParseQuantity(e.ev.Limit); err == nil && uint64(q.Value()) < limits[judge.Check{Kind: e.ev.Kind, Name: e.ev.Name}] {
			continue
		}
		switch e.ev.Kind {
		case eviction.NodePressure:
			st.NodePressure++
		case eviction.EmptyDir, eviction.Pod, eviction.Container:
			st.Evictions++
			c := get(e.ev.Kind, e.ev.Name)
			c.Evictions++
			if q, err := resource.ParseQuantity(e.ev.Limit); err == nil && c.LimitBytes == 0 {
				c.LimitBytes = q.Value() // evicted before any sample: the message still names the limit
			}
		}
	}
	var worst float64
	var raises []string
	for _, c := range checks {
		if c.LimitBytes > 0 {
			c.UsedRatio = float64(c.PeakBytes) / float64(c.LimitBytes)
		}
		worst = max(worst, c.UsedRatio)
		if c.Evictions > 0 || c.UsedRatio >= w.cfg.Threshold {
			if n := raise.Bytes(uint64(c.LimitBytes), uint64(c.PeakBytes), w.cfg.Factor, w.cfg.Headroom, w.cfg.Max); n > 0 {
				c.SuggestedLimit = resource.NewQuantity(int64(n), resource.BinarySI).String()
				raises = append(raises, strings.TrimSpace(c.Kind+" "+c.Name))
			}
		}
		st.Checks = append(st.Checks, *c)
	}
	sort.Slice(st.Checks, func(i, j int) bool {
		a, b := st.Checks[i], st.Checks[j]
		if order[a.Kind] != order[b.Kind] {
			return order[a.Kind] < order[b.Kind]
		}
		return a.Name < b.Name
	})
	sort.Strings(raises)
	st.Used = fmt.Sprintf("%.0f%%", worst*100)
	switch {
	case len(raises) > 0:
		st.Recommendation = "raise " + strings.Join(raises, ", ")
	case len(st.Checks) == 0 && st.NodePressure > 0:
		st.Recommendation = "node disk pressure, no limit to raise"
	case len(st.Checks) == 0:
		st.Recommendation = "no ephemeral-storage limit"
	default:
		st.Recommendation = "within limits"
	}
	return st
}
