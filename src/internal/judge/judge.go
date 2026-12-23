// Package judge sets a pod's ephemeral-storage use against its limits the way the kubelet's
// eviction manager does (pkg/kubelet/eviction/eviction_manager.go, v1.37.4), so "close to
// eviction" means close to what the kubelet will actually act on.
package judge

import (
	"slices"

	v1 "k8s.io/api/core/v1"
	resourcehelper "k8s.io/component-helpers/resource"

	"github.com/quenchworks/unevict/src/internal/eviction"
	"github.com/quenchworks/unevict/src/internal/stats"
)

// Check is one limit the kubelet enforces on the pod, with the usage it compares against it.
type Check struct {
	Kind  eviction.Kind // EmptyDir, Pod or Container
	Name  string        // the volume or container; empty for the pod check
	Used  uint64
	Limit uint64
}

// Ratio is Used/Limit; above 1 the kubelet evicts on its next pass.
func (c Check) Ratio() float64 { return float64(c.Used) / float64(c.Limit) }

// Limits is every limit Checks would compare on a pod with this spec, by kind and name.
func Limits(spec v1.PodSpec) map[Check]uint64 {
	use := stats.Pod{Volumes: map[string]uint64{}}
	for _, v := range spec.Volumes {
		use.Volumes[v.Name] = 0
	}
	for _, c := range slices.Concat(spec.InitContainers, spec.Containers) {
		use.Containers = append(use.Containers, stats.Container{Name: c.Name})
	}
	out := map[Check]uint64{}
	for _, c := range Checks(&v1.Pod{Spec: spec}, use, false) {
		out[Check{Kind: c.Kind, Name: c.Name}] = c.Limit
	}
	return out
}

// Checks lists every local-storage limit the kubelet would check on pod, in the kubelet's order
// (emptyDir, pod, container). dedicatedImageFs is the node's: with a separate image filesystem the
// kubelet counts only logs against a container's limit, not its write layer.
func Checks(pod *v1.Pod, use stats.Pod, dedicatedImageFs bool) []Check {
	var out []Check
	for _, vol := range pod.Spec.Volumes {
		ed := vol.EmptyDir
		// tmpfs-backed emptyDirs are limited by the kernel; the eviction manager skips them.
		if ed == nil || ed.Medium == v1.StorageMediumMemory || ed.SizeLimit == nil || ed.SizeLimit.Sign() != 1 {
			continue
		}
		if used, ok := use.Volumes[vol.Name]; ok {
			out = append(out, Check{eviction.EmptyDir, vol.Name, used, uint64(ed.SizeLimit.Value())})
		}
	}
	// The same helper the kubelet calls: pod-level resources, sidecars and init containers included.
	if lim, ok := resourcehelper.PodLimits(pod, resourcehelper.PodResourcesOptions{})[v1.ResourceEphemeralStorage]; ok && lim.Value() > 0 {
		out = append(out, Check{eviction.Pod, "", use.Total, uint64(lim.Value())})
	}
	limits := map[string]int64{}
	for _, c := range pod.Spec.Containers {
		limits[c.Name] = c.Resources.Limits.StorageEphemeral().Value()
	}
	for _, c := range pod.Spec.InitContainers {
		if c.RestartPolicy != nil && *c.RestartPolicy == v1.ContainerRestartPolicyAlways {
			limits[c.Name] = c.Resources.Limits.StorageEphemeral().Value()
		}
	}
	for _, c := range use.Containers {
		if lim := limits[c.Name]; lim > 0 {
			used := c.Logs
			if !dedicatedImageFs {
				used += c.Rootfs
			}
			out = append(out, Check{eviction.Container, c.Name, used, uint64(lim)})
		}
	}
	return out
}
