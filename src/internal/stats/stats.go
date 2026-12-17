// Package stats reads the kubelet's /stats/summary (stats/v1alpha1) for what the eviction manager
// compares against ephemeral-storage limits. Only the fields unevict uses are declared; the JSON
// names are the kubelet's (checked on v1.37.4).
package stats

import (
	"encoding/json"
	"fmt"
)

type fs struct {
	UsedBytes     *uint64 `json:"usedBytes,omitempty"`
	CapacityBytes *uint64 `json:"capacityBytes,omitempty"`
}

type summary struct {
	Node struct {
		Fs      *fs `json:"fs,omitempty"`
		Runtime *struct {
			ImageFs *fs `json:"imageFs,omitempty"`
		} `json:"runtime,omitempty"`
	} `json:"node"`
	Pods []struct {
		PodRef struct {
			Name      string `json:"name"`
			Namespace string `json:"namespace"`
			UID       string `json:"uid"`
		} `json:"podRef"`
		Containers []struct {
			Name   string `json:"name"`
			Rootfs *fs    `json:"rootfs,omitempty"`
			Logs   *fs    `json:"logs,omitempty"`
		} `json:"containers"`
		Volume []struct {
			fs               // the kubelet embeds FsStats with json:"", so usedBytes is inline
			Name   string    `json:"name,omitempty"`
			PVCRef *struct{} `json:"pvcRef,omitempty"`
		} `json:"volume,omitempty"`
		EphemeralStorage *fs `json:"ephemeral-storage,omitempty"`
	} `json:"pods"`
}

// Container is one container's share of the pod's ephemeral storage.
type Container struct {
	Name         string
	Rootfs, Logs uint64 // write layer and log bytes
}

// Pod is one pod's ephemeral-storage use on its node.
type Pod struct {
	Namespace, Name, UID string
	Total                uint64 // containers plus emptyDir-backed volumes, as the kubelet sums it
	Containers           []Container
	Volumes              map[string]uint64 // volumes not backed by a PVC, by name
}

func val(f *fs) uint64 {
	if f == nil || f.UsedBytes == nil {
		return 0
	}
	return *f.UsedBytes
}

// Node is one node's summary: its pods, and whether images live on their own filesystem.
type Node struct {
	// DedicatedImageFs: the kubelet then counts only logs against a container's limit.
	// ponytail: guessed from capacities (the kubelet compares devices); two filesystems of equal
	// size read as shared. A per-node override comes with the operator flags if that bites.
	DedicatedImageFs bool
	Pods             []Pod
}

func capacity(f *fs) uint64 {
	if f == nil || f.CapacityBytes == nil {
		return 0
	}
	return *f.CapacityBytes
}

// Parse reads one node's summary.
func Parse(b []byte) (Node, error) {
	var s summary
	if err := json.Unmarshal(b, &s); err != nil {
		return Node{}, fmt.Errorf("stats summary: %w", err)
	}
	var n Node
	if rt := s.Node.Runtime; rt != nil && rt.ImageFs != nil {
		n.DedicatedImageFs = capacity(rt.ImageFs) != 0 && capacity(rt.ImageFs) != capacity(s.Node.Fs)
	}
	for _, p := range s.Pods {
		pod := Pod{Namespace: p.PodRef.Namespace, Name: p.PodRef.Name, UID: p.PodRef.UID,
			Total: val(p.EphemeralStorage), Volumes: map[string]uint64{}}
		for _, c := range p.Containers {
			pod.Containers = append(pod.Containers, Container{Name: c.Name, Rootfs: val(c.Rootfs), Logs: val(c.Logs)})
		}
		for _, v := range p.Volume {
			if v.PVCRef == nil {
				pod.Volumes[v.Name] = val(&v.fs)
			}
		}
		n.Pods = append(n.Pods, pod)
	}
	return n, nil
}
