package v1alpha1

import (
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime/schema"
)

var GroupVersion = schema.GroupVersion{Group: Group, Version: "v1alpha1"}

// StorageReportResource is the plural resource the dynamic client addresses.
var StorageReportResource = GroupVersion.WithResource("storagereports")

// StorageReport is ephemeral-storage use against the kubelet's local-storage limits for one workload over the
// operator's window. It has no spec: the operator writes the status and nothing reads a desired state.
type StorageReport struct {
	metav1.TypeMeta   `json:",inline"`
	metav1.ObjectMeta `json:"metadata,omitempty"`
	Status            StorageReportStatus `json:"status,omitempty"`
}

// StorageReportStatus is the measurement and what to do about it.
type StorageReportStatus struct {
	Workload WorkloadRef `json:"workload"`
	// Window is how much history the numbers cover, e.g. "1h0m0s".
	Window string `json:"window"`
	// Updated is when the operator last wrote this status (RFC 3339).
	Updated string `json:"updated"`
	// Evictions counts the workload's pods the kubelet evicted for local storage inside the window.
	Evictions uint64 `json:"evictions"`
	// Used is the worst check's peak as a share of its limit, as a percentage, for kubectl get.
	Used           string  `json:"used"`
	Recommendation string  `json:"recommendation"`
	Checks         []Check `json:"checks"`
	// NodePressure counts evictions for node DiskPressure, which no limit on the workload explains:
	// reported, never raised.
	NodePressure uint64 `json:"nodePressure,omitempty"`
	// LastAction is the operator's last change to the workload, if it made one.
	LastAction *Action `json:"lastAction,omitempty"`
	// ProposedPatch is the JSON patch the operator would apply if the workload carried raise=true; empty when
	// nothing would change or the workload has opted in.
	ProposedPatch string `json:"proposedPatch,omitempty"`
}

// WorkloadRef names the workload a report covers.
type WorkloadRef struct {
	Kind string `json:"kind"`
	Name string `json:"name"`
}

// Check is one limit the kubelet enforces, summed across the workload's pods, in the kubelet's order: an
// emptyDir's sizeLimit, the pod's summed limits.ephemeral-storage, then each container's.
type Check struct {
	// Kind is the eviction.Kind value (emptyDir, pod or container); Name the volume or container, empty for the
	// pod check.
	Kind string `json:"kind"`
	Name string `json:"name,omitempty"`
	// LimitBytes is the limit the kubelet compares against.
	LimitBytes int64 `json:"limitBytes"`
	// PeakBytes is the highest use any pod reached in the window, split into the write layer (RootfsBytes),
	// container logs (LogsBytes) and emptyDir volumes (VolumeBytes) so the part that fills it is named.
	PeakBytes   int64 `json:"peakBytes"`
	RootfsBytes int64 `json:"rootfsBytes,omitempty"`
	LogsBytes   int64 `json:"logsBytes,omitempty"`
	VolumeBytes int64 `json:"volumeBytes,omitempty"`
	// UsedRatio is PeakBytes over LimitBytes.
	UsedRatio float64 `json:"usedRatio"`
	// Evictions counts the evictions this check caused, read from the kubelet's eviction message.
	Evictions uint64 `json:"evictions"`
	// SuggestedLimit is the value the operator would raise to, as a quantity; empty when none is needed.
	SuggestedLimit string `json:"suggestedLimit,omitempty"`
}

// Action records a change the operator made.
type Action struct {
	Time    string `json:"time"`
	Message string `json:"message"`
}
