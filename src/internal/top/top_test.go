package top

import (
	"testing"

	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"

	"github.com/quenchworks/unevict/src/internal/eviction"
	"github.com/quenchworks/unevict/src/internal/stats"
)

func running(name, uid, limit string) corev1.Pod {
	return corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{Namespace: "shop", Name: name, UID: types.UID(uid)},
		Spec: corev1.PodSpec{NodeName: "n1", Containers: []corev1.Container{{Name: "app",
			Resources: corev1.ResourceRequirements{Limits: corev1.ResourceList{corev1.ResourceEphemeralStorage: resource.MustParse(limit)}}}}},
		Status: corev1.PodStatus{Phase: corev1.PodRunning},
	}
}

func TestRank(t *testing.T) {
	gone := corev1.Pod{ObjectMeta: metav1.ObjectMeta{Namespace: "shop", Name: "gone"},
		Status: corev1.PodStatus{Phase: corev1.PodFailed, Reason: "Evicted",
			Message: `Container app exceeded its local ephemeral storage limit "64Mi". `}}
	pods := []corev1.Pod{running("half", "u1", "1Ki"), gone, running("full", "u2", "1Ki"), running("unseen", "u3", "1Ki")}
	nodes := map[string]stats.Node{"n1": {Pods: []stats.Pod{
		{UID: "u1", Total: 512, Containers: []stats.Container{{Name: "app", Rootfs: 512}}},
		{UID: "u2", Total: 1000, Containers: []stats.Container{{Name: "app", Rootfs: 900, Logs: 100}}},
	}}}
	rows := Rank(pods, nodes)
	if len(rows) != 5 { // the eviction, then pod + container checks for full and half; unseen has no stats
		t.Fatalf("rows = %d, want 5: %+v", len(rows), rows)
	}
	if r := rows[0]; !r.Evicted || r.Pod != "gone" || r.Check.Kind != eviction.Container || r.Check.Name != "app" || r.LimitText != "64Mi" {
		t.Errorf("first row = %+v, want the eviction", r)
	}
	if rows[1].Pod != "full" || rows[4].Pod != "half" {
		t.Errorf("live rows not worst first: %s .. %s", rows[1].Pod, rows[4].Pod)
	}
}
