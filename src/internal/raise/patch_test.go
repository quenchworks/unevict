package raise

import (
	"encoding/json"
	"testing"

	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"

	"github.com/quenchworks/unevict/src/internal/eviction"
)

const deployment = `{"apiVersion": "apps/v1", "kind": "Deployment", "metadata": {"name": "api"},
 "spec": {"template": {"spec": {
  "initContainers": [{"name": "proxy", "resources": {"limits": {"ephemeral-storage": "64Mi"}}}],
  "containers": [
   {"name": "sidecar"},
   {"name": "app", "resources": {"limits": {"ephemeral-storage": "64Mi"}, "requests": {"ephemeral-storage": "67108864"}}}
  ],
  "volumes": [{"name": "conf", "configMap": {"name": "c"}}, {"name": "cache", "emptyDir": {"sizeLimit": "64Mi"}}]
 }}}}`

func TestPatch(t *testing.T) {
	var obj unstructured.Unstructured
	if err := json.Unmarshal([]byte(deployment), &obj.Object); err != nil {
		t.Fatal(err)
	}
	ops, err := Patch(&obj, []Change{
		{eviction.Container, "app", 64 * mi, 96 * mi},
		{eviction.Container, "proxy", 64 * mi, 96 * mi},
		{eviction.EmptyDir, "cache", 64 * mi, 96 * mi},
	})
	if err != nil {
		t.Fatal(err)
	}
	got, _ := json.Marshal(ops)
	want := `[` +
		`{"op":"test","path":"/spec/template/spec/containers/1/resources/limits/ephemeral-storage","value":"64Mi"},` +
		`{"op":"replace","path":"/spec/template/spec/containers/1/resources/limits/ephemeral-storage","value":"96Mi"},` +
		`{"op":"test","path":"/spec/template/spec/containers/1/resources/requests/ephemeral-storage","value":"67108864"},` +
		`{"op":"replace","path":"/spec/template/spec/containers/1/resources/requests/ephemeral-storage","value":"96Mi"},` +
		`{"op":"test","path":"/spec/template/spec/initContainers/0/resources/limits/ephemeral-storage","value":"64Mi"},` +
		`{"op":"replace","path":"/spec/template/spec/initContainers/0/resources/limits/ephemeral-storage","value":"96Mi"},` +
		`{"op":"test","path":"/spec/template/spec/volumes/1/emptyDir/sizeLimit","value":"64Mi"},` +
		`{"op":"replace","path":"/spec/template/spec/volumes/1/emptyDir/sizeLimit","value":"96Mi"}]`
	if string(got) != want {
		t.Errorf("patch:\n got %s\nwant %s", got, want)
	}
	if _, err := Patch(&obj, []Change{{eviction.Container, "gone", 1, 2}}); err == nil {
		t.Error("a container missing from the template patched without error")
	}
}
