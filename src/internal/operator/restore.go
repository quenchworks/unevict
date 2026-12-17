package operator

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"strings"

	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/types"

	api "github.com/quenchworks/unevict/src/api/v1alpha1"
	"github.com/quenchworks/unevict/src/internal/raise"
)

// restoreAll puts back the first values on every templated workload that carries restore=true,
// listing each kind once a tick.
func (o *operator) restoreAll(ctx context.Context) {
	for kind := range templated {
		list, err := o.dyn.Resource(workloadGVR[kind]).Namespace("").List(ctx, metav1.ListOptions{})
		if err != nil {
			slog.Warn("restore list", "kind", kind, "err", err)
			continue
		}
		for i := range list.Items {
			obj := &list.Items[i]
			if obj.GetAnnotations()[api.RestoreAnnotation] != "true" {
				continue
			}
			wk := workloadKey{obj.GetNamespace(), kind, obj.GetName()}
			msg, err := o.restore(ctx, wk, obj)
			if err != nil {
				slog.Warn("restore", "workload", wk.String(), "err", err)
				continue
			}
			o.event(ctx, wk, corev1.EventTypeNormal, "EphemeralStorageRestored", msg)
		}
	}
}

func annotationPath(k string) string {
	return "/metadata/annotations/" + strings.ReplaceAll(strings.ReplaceAll(k, "~", "~0"), "/", "~1")
}

// restore sets every value in the raised annotation back and drops the opt-in. Under a Namespace
// opt-in it writes raise=false instead, since removing the key would hand the workload back to it.
func (o *operator) restore(ctx context.Context, wk workloadKey, obj *unstructured.Unstructured) (string, error) {
	ann := obj.GetAnnotations()
	kept := map[string]string{}
	_ = json.Unmarshal([]byte(ann[api.RaisedAnnotation]), &kept)
	var ops []raise.Op
	var done []string
	for _, list := range []string{"initContainers", "containers"} {
		ctrs, _, _ := unstructured.NestedSlice(obj.Object, "spec", "template", "spec", list)
		for i, raw := range ctrs {
			c, _ := raw.(map[string]any)
			name, _ := c["name"].(string)
			to, ok := kept["container/"+name]
			cur, has, _ := unstructured.NestedString(c, "resources", "limits", "ephemeral-storage")
			if !ok || !has {
				continue
			}
			base := fmt.Sprintf("/spec/template/spec/%s/%d/resources", list, i)
			ops = append(ops, raise.Op{Op: "replace", Path: base + "/limits/ephemeral-storage", Value: to})
			if req, ok, _ := unstructured.NestedString(c, "resources", "requests", "ephemeral-storage"); ok && sameQuantity(req, cur) {
				ops = append(ops, raise.Op{Op: "replace", Path: base + "/requests/ephemeral-storage", Value: to})
			}
			done = append(done, fmt.Sprintf("container/%s %s", name, to))
		}
	}
	vols, _, _ := unstructured.NestedSlice(obj.Object, "spec", "template", "spec", "volumes")
	for i, raw := range vols {
		v, _ := raw.(map[string]any)
		name, _ := v["name"].(string)
		if to, ok := kept["volume/"+name]; ok {
			if _, has, _ := unstructured.NestedString(v, "emptyDir", "sizeLimit"); has {
				ops = append(ops, raise.Op{Op: "replace", Path: fmt.Sprintf("/spec/template/spec/volumes/%d/emptyDir/sizeLimit", i), Value: to})
				done = append(done, fmt.Sprintf("volume/%s %s", name, to))
			}
		}
	}
	nsRaise := false
	if ns, err := o.dyn.Resource(namespaceGVR).Get(ctx, wk.Namespace, metav1.GetOptions{}); err == nil {
		nsRaise = ns.GetAnnotations()[api.RaiseAnnotation] == "true"
	}
	for _, k := range []string{api.RestoreAnnotation, api.RaisedAnnotation, api.RaiseAnnotation} {
		_, set := ann[k]
		switch {
		case k == api.RaiseAnnotation && nsRaise:
			ops = append(ops, raise.Op{Op: "add", Path: annotationPath(k), Value: "false"})
		case set:
			ops = append(ops, raise.Op{Op: "remove", Path: annotationPath(k)})
		}
	}
	b, _ := json.Marshal(ops)
	if _, err := o.dyn.Resource(workloadGVR[wk.Kind]).Namespace(wk.Namespace).Patch(ctx, wk.Name, types.JSONPatchType, b, metav1.PatchOptions{}); err != nil {
		return "", fmt.Errorf("patch %s/%s: %w", wk.Kind, wk.Name, err)
	}
	delete(o.raisedAt, wk)
	if len(done) == 0 {
		return "restore: no recorded value to put back, opt-in removed", nil
	}
	return "restored ephemeral storage: " + strings.Join(done, ", "), nil
}

func sameQuantity(a, b string) bool {
	qa, ea := resource.ParseQuantity(a)
	qb, eb := resource.ParseQuantity(b)
	return ea == nil && eb == nil && qa.Cmp(qb) == 0
}
