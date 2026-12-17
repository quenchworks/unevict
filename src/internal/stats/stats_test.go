package stats

import "testing"

// Shaped like a kubelet /stats/summary response, trimmed to the fields unevict reads plus a few it
// ignores, so an unknown field cannot break the parse.
const summaryJSON = `{
 "node": {"nodeName": "kind-worker", "fs": {"usedBytes": 1, "capacityBytes": 100},
  "runtime": {"imageFs": {"capacityBytes": 100}}},
 "pods": [{
  "podRef": {"name": "api-7d9", "namespace": "shop", "uid": "u1"},
  "startTime": "2026-12-16T10:00:00Z",
  "containers": [
   {"name": "app", "rootfs": {"usedBytes": 300, "capacityBytes": 9}, "logs": {"usedBytes": 50}},
   {"name": "sidecar"}
  ],
  "volume": [
   {"name": "cache", "usedBytes": 600, "capacityBytes": 9},
   {"name": "data", "usedBytes": 9999, "pvcRef": {"name": "data-0", "namespace": "shop"}}
  ],
  "ephemeral-storage": {"usedBytes": 950, "availableBytes": 5}
 }]
}`

func TestParse(t *testing.T) {
	node, err := Parse([]byte(summaryJSON))
	if err != nil {
		t.Fatal(err)
	}
	if node.DedicatedImageFs {
		t.Error("image fs of the node fs's size read as dedicated")
	}
	pods := node.Pods
	if len(pods) != 1 {
		t.Fatalf("pods = %d, want 1", len(pods))
	}
	p := pods[0]
	if p.Namespace != "shop" || p.Name != "api-7d9" || p.UID != "u1" || p.Total != 950 {
		t.Errorf("pod = %+v", p)
	}
	if len(p.Containers) != 2 || p.Containers[0] != (Container{"app", 300, 50}) || p.Containers[1] != (Container{Name: "sidecar"}) {
		t.Errorf("containers = %+v", p.Containers)
	}
	if len(p.Volumes) != 1 || p.Volumes["cache"] != 600 {
		t.Errorf("volumes = %v, want only cache=600 (the PVC is not ephemeral)", p.Volumes)
	}
	if n, _ := Parse([]byte(`{"node": {"fs": {"capacityBytes": 100}, "runtime": {"imageFs": {"capacityBytes": 500}}}}`)); !n.DedicatedImageFs {
		t.Error("separate image fs not detected")
	}
	if _, err := Parse([]byte(`{"pods": [`)); err == nil {
		t.Error("truncated JSON parsed without error")
	}
}
