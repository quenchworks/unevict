package raise

import (
	"reflect"
	"testing"

	v1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"

	"github.com/quenchworks/unevict/src/internal/eviction"
)

const mi = 1 << 20

func TestBytes(t *testing.T) {
	for _, c := range []struct{ limit, peak, max, want uint64 }{
		{64 * mi, 0, 0, 96 * mi},         // factor wins
		{64 * mi, 100 * mi, 0, 125 * mi}, // peak plus headroom wins
		{64 * mi, 0, 80 * mi, 80 * mi},   // capped
		{80 * mi, 0, 80 * mi, 0},         // already at the cap: no change
		{64*mi + 1, 0, 0, 97 * mi},       // rounded up to a whole MiB
	} {
		if got := Bytes(c.limit, c.peak, 1.5, 0.25, c.max); got != c.want {
			t.Errorf("Bytes(%d, %d, max %d) = %d, want %d", c.limit, c.peak, c.max, got, c.want)
		}
	}
}

func TestPlan(t *testing.T) {
	q := func(s string) v1.ResourceRequirements {
		return v1.ResourceRequirements{Limits: v1.ResourceList{v1.ResourceEphemeralStorage: resource.MustParse(s)}}
	}
	always := v1.ContainerRestartPolicyAlways
	size := resource.MustParse("64Mi")
	spec := &v1.PodSpec{
		InitContainers: []v1.Container{{Name: "setup", Resources: q("64Mi")}, {Name: "proxy", Resources: q("64Mi"), RestartPolicy: &always}},
		Containers:     []v1.Container{{Name: "app", Resources: q("64Mi")}, {Name: "bare"}},
		Volumes:        []v1.Volume{{Name: "cache", VolumeSource: v1.VolumeSource{EmptyDir: &v1.EmptyDirVolumeSource{SizeLimit: &size}}}},
	}
	peaks := map[string]uint64{"app": 100 * mi}
	for _, c := range []struct {
		kind eviction.Kind
		name string
		want []Change
	}{
		{eviction.EmptyDir, "cache", []Change{{eviction.EmptyDir, "cache", 64 * mi, 96 * mi}}},
		{eviction.Container, "app", []Change{{eviction.Container, "app", 64 * mi, 125 * mi}}},
		{eviction.Pod, "", []Change{{eviction.Container, "proxy", 64 * mi, 96 * mi}, {eviction.Container, "app", 64 * mi, 125 * mi}}},
		{eviction.NodePressure, "", nil},
	} {
		if got := Plan(spec, c.kind, c.name, peaks, 1.5, 0.25, 0); !reflect.DeepEqual(got, c.want) {
			t.Errorf("Plan(%s %q):\n got %+v\nwant %+v", c.kind, c.name, got, c.want)
		}
	}
}
