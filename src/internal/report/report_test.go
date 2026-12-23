package report

import (
	"testing"
	"time"

	v1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	api "github.com/quenchworks/unevict/src/api/v1alpha1"
	"github.com/quenchworks/unevict/src/internal/eviction"
	"github.com/quenchworks/unevict/src/internal/judge"
	"github.com/quenchworks/unevict/src/internal/stats"
)

const mi = 1 << 20

func pod() *v1.Pod {
	size := resource.MustParse("100Mi")
	return &v1.Pod{
		ObjectMeta: metav1.ObjectMeta{Name: "p", Namespace: "ns", UID: "u1"},
		Spec: v1.PodSpec{
			Containers: []v1.Container{{Name: "app", Resources: v1.ResourceRequirements{
				Limits: v1.ResourceList{v1.ResourceEphemeralStorage: resource.MustParse("64Mi")}}}},
			Volumes: []v1.Volume{{Name: "cache", VolumeSource: v1.VolumeSource{EmptyDir: &v1.EmptyDirVolumeSource{SizeLimit: &size}}}},
		},
	}
}

func use(rootfs, logs, cache uint64) stats.Pod {
	return stats.Pod{Namespace: "ns", Name: "p", UID: "u1", Total: rootfs + logs + cache,
		Containers: []stats.Container{{Name: "app", Rootfs: rootfs, Logs: logs}},
		Volumes:    map[string]uint64{"cache": cache}}
}

func TestStatus(t *testing.T) {
	w := New(Config{Span: time.Hour, Threshold: 0.9, Factor: 1.5, Headroom: 0.25})
	t0 := time.Date(2026, 12, 16, 12, 0, 0, 0, time.UTC)
	ref := api.WorkloadRef{Kind: "Deployment", Name: "writer"}

	w.Observe(t0, "k", pod(), use(10*mi, 2*mi, 30*mi), false)
	w.Observe(t0.Add(time.Minute), "k", pod(), use(50*mi, 8*mi, 20*mi), false) // container at 58/64 = 91%
	w.Evicted(t0.Add(2*time.Minute), "k", "u1", eviction.Parse(`Container app exceeded its local ephemeral storage limit "64Mi". `))
	w.Evicted(t0.Add(3*time.Minute), "k", "u1", eviction.Parse(`Container app exceeded its local ephemeral storage limit "64Mi". `)) // same pod
	w.Evicted(t0.Add(3*time.Minute), "k", "u2", eviction.Parse(`The node was low on resource: ephemeral-storage. `))

	st := w.Status(t0.Add(4*time.Minute), "k", ref)
	if st.Evictions != 1 || st.NodePressure != 1 {
		t.Fatalf("evictions %d nodePressure %d, want 1 and 1", st.Evictions, st.NodePressure)
	}
	// The pod check sums the container limits (64Mi) but counts the emptyDir too, so it trips first:
	// 50+8+20 = 78Mi, the kubelet's ordering that DESIGN.md records.
	if len(st.Checks) != 3 || st.Checks[0].Kind != "emptyDir" || st.Checks[1].Kind != "pod" || st.Checks[2].Kind != "container" {
		t.Fatalf("checks in kubelet order: %+v", st.Checks)
	}
	if p := st.Checks[1]; p.PeakBytes != 78*mi || p.RootfsBytes != 50*mi || p.LogsBytes != 8*mi || p.VolumeBytes != 20*mi || p.SuggestedLimit != "98Mi" {
		t.Fatalf("pod check %+v: 78Mi * 1.25 = 97.5Mi rounds up to 98Mi", p)
	}
	c := st.Checks[2]
	if c.PeakBytes != 58*mi || c.RootfsBytes != 50*mi || c.LogsBytes != 8*mi || c.Evictions != 1 {
		t.Fatalf("container check %+v", c)
	}
	// 64Mi * 1.5 = 96Mi beats 58Mi * 1.25
	if c.SuggestedLimit != "96Mi" || st.Recommendation != "raise container app, pod" {
		t.Fatalf("suggested %q recommendation %q", c.SuggestedLimit, st.Recommendation)
	}
	if e := st.Checks[0]; e.PeakBytes != 30*mi || e.VolumeBytes != 30*mi || e.SuggestedLimit != "" {
		t.Fatalf("emptyDir check %+v: 30%% of its limit needs no raise", e)
	}
	if st.Used != "122%" {
		t.Fatalf("used %q", st.Used)
	}

	// An hour later everything has left the window.
	if st := w.Status(t0.Add(2*time.Hour), "k", ref); len(st.Checks) != 0 || st.Evictions != 0 || st.Recommendation != "no ephemeral-storage limit" {
		t.Fatalf("after the window: %+v", st)
	}
}

func TestEvictionWithoutSamples(t *testing.T) {
	w := New(Config{Span: time.Hour, Threshold: 0.9, Factor: 1.5, Headroom: 0.25})
	now := time.Date(2026, 12, 16, 12, 0, 0, 0, time.UTC)
	w.Evicted(now, "k", "u9", eviction.Parse(`Usage of EmptyDir volume "cache" exceeds the limit "1Gi". `))
	st := w.Status(now, "k", api.WorkloadRef{Kind: "Job", Name: "j"})
	c := st.Checks[0]
	if c.Kind != "emptyDir" || c.Name != "cache" || c.LimitBytes != 1<<30 || c.SuggestedLimit != "1536Mi" {
		t.Fatalf("limit from the message and a raise by factor: %+v", c)
	}
}

// A pod of the old template, created and evicted after the raise while the rollout is under way, says nothing
// about the new limit; an eviction at the new limit does.
func TestStatusAt(t *testing.T) {
	w := New(Config{Span: time.Hour, Threshold: 0.9, Factor: 1.5, Headroom: 0.25})
	t0 := time.Date(2026, 12, 16, 12, 0, 0, 0, time.UTC)
	raised := pod()
	raised.UID = "u2"
	raised.Spec.Containers[0].Resources.Limits[v1.ResourceEphemeralStorage] = resource.MustParse("96Mi")
	limits := judge.Limits(raised.Spec)
	w.Observe(t0, "k", pod(), use(60*mi, 0, 0), false)
	w.Evicted(t0.Add(time.Minute), "k", "u1", eviction.Parse(`Pod ephemeral local storage usage exceeds the total limit of containers 64Mi. `))
	w.Evicted(t0.Add(time.Minute), "k", "u3", eviction.Parse(`Container app exceeded its local ephemeral storage limit "64Mi". `))
	w.Observe(t0.Add(2*time.Minute), "k", raised, use(10*mi, 0, 0), false)
	ref := api.WorkloadRef{Kind: "Deployment", Name: "writer"}
	if st := w.StatusAt(t0.Add(3*time.Minute), "k", ref, limits); st.Evictions != 0 || st.Recommendation != "within limits" {
		t.Fatalf("a pod at the old limit counts against the new one: %+v", st)
	}
	if st := w.Status(t0.Add(3*time.Minute), "k", ref); st.Evictions != 2 {
		t.Fatalf("the report itself keeps the evictions: %+v", st)
	}
	w.Evicted(t0.Add(4*time.Minute), "k", "u4", eviction.Parse(`Container app exceeded its local ephemeral storage limit "96Mi". `))
	if st := w.StatusAt(t0.Add(5*time.Minute), "k", ref, limits); st.Evictions != 1 {
		t.Fatalf("an eviction at the new limit must count: %+v", st)
	}
}
