package judge

import (
	"reflect"
	"testing"

	v1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"

	"github.com/quenchworks/unevict/src/internal/eviction"
	"github.com/quenchworks/unevict/src/internal/stats"
)

func es(q string) v1.ResourceRequirements {
	return v1.ResourceRequirements{Limits: v1.ResourceList{v1.ResourceEphemeralStorage: resource.MustParse(q)}}
}

func TestChecks(t *testing.T) {
	always := v1.ContainerRestartPolicyAlways
	size := resource.MustParse("1Ki")
	pod := &v1.Pod{Spec: v1.PodSpec{
		InitContainers: []v1.Container{
			{Name: "setup", Resources: es("4Ki")},                         // runs to completion: not checked per container
			{Name: "proxy", Resources: es("2Ki"), RestartPolicy: &always}, // sidecar: checked, and counted in the pod limit
		},
		Containers: []v1.Container{
			{Name: "app", Resources: es("3Ki")},
			{Name: "nolimit"},
		},
		Volumes: []v1.Volume{
			{Name: "cache", VolumeSource: v1.VolumeSource{EmptyDir: &v1.EmptyDirVolumeSource{SizeLimit: &size}}},
			{Name: "shm", VolumeSource: v1.VolumeSource{EmptyDir: &v1.EmptyDirVolumeSource{Medium: v1.StorageMediumMemory, SizeLimit: &size}}},
			{Name: "scratch", VolumeSource: v1.VolumeSource{EmptyDir: &v1.EmptyDirVolumeSource{}}},
		},
	}}
	use := stats.Pod{Total: 6000,
		Containers: []stats.Container{{Name: "app", Rootfs: 2500, Logs: 700}, {Name: "nolimit", Rootfs: 900}, {Name: "proxy", Rootfs: 100, Logs: 50}},
		Volumes:    map[string]uint64{"cache": 1500, "shm": 9000, "scratch": 9000}}

	// Pod limit: app 3Ki + proxy 2Ki = 5Ki; setup's 4Ki is below that, so the sum wins.
	want := []Check{
		{eviction.EmptyDir, "cache", 1500, 1024},
		{eviction.Pod, "", 6000, 5 * 1024},
		{eviction.Container, "app", 3200, 3 * 1024},
		{eviction.Container, "proxy", 150, 2 * 1024},
	}
	if got := Checks(pod, use, false); !reflect.DeepEqual(got, want) {
		t.Errorf("shared image fs:\n got %+v\nwant %+v", got, want)
	}
	// With a dedicated image filesystem only logs count against a container's limit.
	want[2].Used, want[3].Used = 700, 50
	if got := Checks(pod, use, true); !reflect.DeepEqual(got, want) {
		t.Errorf("dedicated image fs:\n got %+v\nwant %+v", got, want)
	}
	if r := want[0].Ratio(); r <= 1 {
		t.Errorf("cache ratio = %v, want > 1 (over its sizeLimit)", r)
	}
}
