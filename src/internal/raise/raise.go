// Package raise plans the opt-in fix: which ephemeral-storage limit to raise on a workload's pod
// template after an eviction or a near miss, and to what. It changes nothing itself.
package raise

import (
	"math"

	v1 "k8s.io/api/core/v1"

	"github.com/quenchworks/unevict/src/internal/eviction"
)

// Change is one limit to set on the pod template.
type Change struct {
	Kind     eviction.Kind // EmptyDir: a volume's sizeLimit; Container: a container's limits.ephemeral-storage
	Name     string
	From, To uint64
}

// Bytes is unoom's rule, so the tools raise alike: limit times factor, or the peak plus headroom
// when that is more, rounded up to a whole MiB and capped at max when max > 0. It returns 0 when
// the result is not above limit (already at the cap).
func Bytes(limit, peak uint64, factor, headroom float64, max uint64) uint64 {
	n := uint64(math.Ceil(math.Max(float64(limit)*factor, float64(peak)*(1+headroom))/(1<<20))) << 20
	if max > 0 {
		n = min(n, max)
	}
	if n <= limit {
		return 0
	}
	return n
}

// Plan lists the changes for one tripped (or nearly tripped) check on spec. peaks holds the
// highest use seen per container (write layer plus logs) and per emptyDir volume; a missing peak is
// 0, so an eviction with no samples still raises by factor. The pod check sums container limits
// (the kubelet runs it before the container check, so a one-container pod over its limit is
// evicted by it), so it raises every container that has a limit, sidecars included.
func Plan(spec *v1.PodSpec, kind eviction.Kind, name string, peaks map[string]uint64, factor, headroom float64, max uint64) []Change {
	var out []Change
	switch kind {
	case eviction.EmptyDir:
		for _, vol := range spec.Volumes {
			if vol.Name == name && vol.EmptyDir != nil && vol.EmptyDir.SizeLimit != nil && vol.EmptyDir.SizeLimit.Sign() == 1 {
				from := uint64(vol.EmptyDir.SizeLimit.Value())
				if to := Bytes(from, peaks[name], factor, headroom, max); to > 0 {
					out = append(out, Change{eviction.EmptyDir, name, from, to})
				}
			}
		}
	case eviction.Container, eviction.Pod:
		limited := func(c v1.Container) {
			lim := c.Resources.Limits.StorageEphemeral().Value()
			if lim <= 0 || (kind == eviction.Container && c.Name != name) {
				return
			}
			if to := Bytes(uint64(lim), peaks[c.Name], factor, headroom, max); to > 0 {
				out = append(out, Change{eviction.Container, c.Name, uint64(lim), to})
			}
		}
		for _, c := range spec.InitContainers {
			if c.RestartPolicy != nil && *c.RestartPolicy == v1.ContainerRestartPolicyAlways {
				limited(c)
			}
		}
		for _, c := range spec.Containers {
			limited(c)
		}
	}
	// Node pressure and unknown evictions are not the limit's fault: nothing to raise.
	return out
}
