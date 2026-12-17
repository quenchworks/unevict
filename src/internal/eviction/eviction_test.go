package eviction

import (
	"fmt"
	"testing"
)

// The messages are built from the kubelet's format strings (helpers.go, v1.37.4), not typed out,
// so a test failure means the parser drifted from them.
const (
	emptyDirMessageFmt                  = "Usage of EmptyDir volume %q exceeds the limit %q. "
	podEphemeralStorageMessageFmt       = "Pod ephemeral local storage usage exceeds the total limit of containers %s. "
	containerEphemeralStorageMessageFmt = "Container %s exceeded its local ephemeral storage limit %q. "
	nodeLowMessageFmt                   = "The node was low on resource: %v. "
)

func TestParse(t *testing.T) {
	for _, c := range []struct {
		msg  string
		want Eviction
	}{
		{fmt.Sprintf(emptyDirMessageFmt, "cache", "512Mi"), Eviction{EmptyDir, "cache", "512Mi"}},
		{fmt.Sprintf(podEphemeralStorageMessageFmt, "1Gi"), Eviction{Pod, "", "1Gi"}},
		{fmt.Sprintf(containerEphemeralStorageMessageFmt, "app", "256Mi"), Eviction{Container, "app", "256Mi"}},
		{fmt.Sprintf(nodeLowMessageFmt, "ephemeral-storage") + "Threshold quantity: 10Gi, available: 2Gi. ", Eviction{Kind: NodePressure}},
		{fmt.Sprintf(nodeLowMessageFmt, "memory"), Eviction{Kind: Unknown}},
		{"", Eviction{Kind: Unknown}},
	} {
		if got := Parse(c.msg); got != c.want {
			t.Errorf("Parse(%q) = %+v, want %+v", c.msg, got, c.want)
		}
	}
}
