// Package eviction reads the kubelet's eviction message on a pod's status and says which
// local-storage check evicted it. The format strings are the kubelet's own
// (pkg/kubelet/eviction/helpers.go, checked on v1.37.4); a kubelet that rewords them yields Unknown.
package eviction

import (
	"regexp"
	"strings"
)

// Kind is the check that evicted a pod.
type Kind string

const (
	EmptyDir     Kind = "emptyDir"     // a volume over emptyDir.sizeLimit
	Pod          Kind = "pod"          // the pod over its containers' summed limits
	Container    Kind = "container"    // one container over its own limit
	NodePressure Kind = "nodePressure" // the node ran low (or, at admission, had DiskPressure); not the limit
	Unknown      Kind = "unknown"
)

// Eviction is what one kubelet message says.
type Eviction struct {
	Kind  Kind
	Name  string // the volume or container named in the message, if any
	Limit string // the limit named in the message, as the kubelet printed it
}

var (
	emptyDirRe  = regexp.MustCompile(`Usage of EmptyDir volume "([^"]+)" exceeds the limit "([^"]+)"\.`)
	podRe       = regexp.MustCompile(`Pod ephemeral local storage usage exceeds the total limit of containers (\S+)\.`)
	containerRe = regexp.MustCompile(`Container (\S+) exceeded its local ephemeral storage limit "([^"]+)"\.`)
)

// Parse classifies the message of a pod whose status reason is "Evicted". The kubelet runs the
// emptyDir check first, then pod, then container, and stops at the first that trips, so one
// message names one check.
func Parse(msg string) Eviction {
	if m := emptyDirRe.FindStringSubmatch(msg); m != nil {
		return Eviction{Kind: EmptyDir, Name: m[1], Limit: m[2]}
	}
	if m := podRe.FindStringSubmatch(msg); m != nil {
		return Eviction{Kind: Pod, Limit: m[1]}
	}
	if m := containerRe.FindStringSubmatch(msg); m != nil {
		return Eviction{Kind: Container, Name: m[1], Limit: m[2]}
	}
	if strings.Contains(msg, "The node was low on resource: ephemeral-storage") ||
		strings.Contains(msg, "The node had condition: [DiskPressure]") {
		return Eviction{Kind: NodePressure}
	}
	return Eviction{Kind: Unknown}
}
