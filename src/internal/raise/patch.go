package raise

import (
	"fmt"

	"k8s.io/apimachinery/pkg/api/resource"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"

	"github.com/quenchworks/unevict/src/internal/eviction"
)

// Op is one JSON Patch (RFC 6902) operation.
type Op struct {
	Op    string `json:"op"`
	Path  string `json:"path"`
	Value any    `json:"value,omitempty"`
}

// Patch turns changes into JSON Patch ops on a workload's pod template (Deployment, StatefulSet,
// DaemonSet, Job, ReplicaSet). Every replace follows a test of the value it replaces, as unoom
// does, so a limit someone changed since unevict read it fails the patch instead of being
// overwritten. A request equal to the old limit moves with it (Guaranteed pods stay Guaranteed).
func Patch(obj *unstructured.Unstructured, changes []Change) ([]Op, error) {
	var ops []Op
	for _, ch := range changes {
		to := resource.NewQuantity(int64(ch.To), resource.BinarySI).String()
		switch ch.Kind {
		case eviction.EmptyDir:
			vols, _, _ := unstructured.NestedSlice(obj.Object, "spec", "template", "spec", "volumes")
			i := index(vols, ch.Name)
			if i < 0 {
				return nil, fmt.Errorf("volume %s not in the pod template", ch.Name)
			}
			old, _, _ := unstructured.NestedString(vols[i].(map[string]any), "emptyDir", "sizeLimit")
			p := fmt.Sprintf("/spec/template/spec/volumes/%d/emptyDir/sizeLimit", i)
			ops = append(ops, Op{"test", p, old}, Op{"replace", p, to})
		case eviction.Container:
			found := false
			for _, list := range []string{"initContainers", "containers"} {
				ctrs, _, _ := unstructured.NestedSlice(obj.Object, "spec", "template", "spec", list)
				i := index(ctrs, ch.Name)
				if i < 0 {
					continue
				}
				found = true
				res, _, _ := unstructured.NestedMap(ctrs[i].(map[string]any), "resources")
				lim, _, _ := unstructured.NestedString(res, "limits", "ephemeral-storage")
				base := fmt.Sprintf("/spec/template/spec/%s/%d/resources", list, i)
				ops = append(ops, Op{"test", base + "/limits/ephemeral-storage", lim}, Op{"replace", base + "/limits/ephemeral-storage", to})
				if req, ok, _ := unstructured.NestedString(res, "requests", "ephemeral-storage"); ok && sameQuantity(req, lim) {
					ops = append(ops, Op{"test", base + "/requests/ephemeral-storage", req}, Op{"replace", base + "/requests/ephemeral-storage", to})
				}
			}
			if !found {
				return nil, fmt.Errorf("container %s not in the pod template", ch.Name)
			}
		}
	}
	return ops, nil
}

func index(items []any, name string) int {
	for i, it := range items {
		if m, ok := it.(map[string]any); ok && m["name"] == name {
			return i
		}
	}
	return -1
}

func sameQuantity(a, b string) bool {
	qa, ea := resource.ParseQuantity(a)
	qb, eb := resource.ParseQuantity(b)
	return ea == nil && eb == nil && qa.Cmp(qb) == 0
}
