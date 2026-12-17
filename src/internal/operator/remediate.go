package operator

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"time"

	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/types"

	api "github.com/quenchworks/unevict/src/api/v1alpha1"
	"github.com/quenchworks/unevict/src/internal/eviction"
	"github.com/quenchworks/unevict/src/internal/raise"
)

var namespaceGVR = schema.GroupVersionResource{Version: "v1", Resource: "namespaces"}

// templated kinds carry a pod template the operator can patch; a bare Pod or a Job cannot have
// ephemeral-storage changed in place, so they are only reported.
var templated = map[string]bool{"Deployment": true, "StatefulSet": true, "DaemonSet": true}

// remediate plans a raise for every check that evicted since the last raise or sits at or over the
// threshold. With raise=true on the workload (or its Namespace, unless the workload says false) it
// applies the plan; otherwise it returns the patch as proposed.
func (o *operator) remediate(ctx context.Context, now time.Time, wk workloadKey, st api.StorageReportStatus) (msg, proposed string, err error) {
	if !templated[wk.Kind] {
		return "", "", nil
	}
	// ponytail: raisedAt lives in memory; after a restart the window is empty too, so nothing old re-raises.
	since := o.window.StatusSince(now, wk.String(), st.Workload, o.raisedAt[wk])
	peaks := map[string]uint64{}
	var hit []api.Check
	for _, c := range since.Checks {
		if c.Name != "" {
			peaks[c.Name] = uint64(c.PeakBytes)
		}
		if c.Evictions > 0 || c.UsedRatio >= o.cfg.Report.Threshold {
			hit = append(hit, c)
		}
	}
	if len(hit) == 0 {
		return "", "", nil
	}
	rc := o.dyn.Resource(workloadGVR[wk.Kind]).Namespace(wk.Namespace)
	obj, err := rc.Get(ctx, wk.Name, metav1.GetOptions{})
	if err != nil {
		return "", "", err
	}
	ann := map[string]string{}
	if ns, err := o.dyn.Resource(namespaceGVR).Get(ctx, wk.Namespace, metav1.GetOptions{}); err == nil {
		for _, k := range []string{api.RaiseAnnotation, api.MaxAnnotation, api.ExcludeContainersAnnotation} {
			if v, ok := ns.GetAnnotations()[k]; ok {
				ann[k] = v
			}
		}
	}
	for k, v := range obj.GetAnnotations() {
		ann[k] = v // the workload's own value wins, so raise=false opts out of a Namespace opt-in
	}
	max := o.cfg.Report.Max
	if v := ann[api.MaxAnnotation]; v != "" {
		q, err := resource.ParseQuantity(v)
		if err != nil {
			return "", "", fmt.Errorf("%s: %w", api.MaxAnnotation, err)
		}
		max = uint64(q.Value())
	}
	tmpl, _, _ := unstructured.NestedMap(obj.Object, "spec", "template", "spec")
	var spec corev1.PodSpec
	if err := runtime.DefaultUnstructuredConverter.FromUnstructured(tmpl, &spec); err != nil {
		return "", "", err
	}
	excluded := strings.FieldsFunc(ann[api.ExcludeContainersAnnotation], func(r rune) bool { return r == ',' || r == ' ' })
	var changes []raise.Change
	seen := map[string]bool{}
	for _, c := range hit {
		for _, ch := range raise.Plan(&spec, eviction.Kind(c.Kind), c.Name, peaks, o.cfg.Report.Factor, o.cfg.Report.Headroom, max) {
			k := string(ch.Kind) + "/" + ch.Name
			if seen[k] || (ch.Kind == eviction.Container && slices.Contains(excluded, ch.Name)) {
				continue
			}
			seen[k] = true // the pod check and a container check can plan the same container
			changes = append(changes, ch)
		}
	}
	if len(changes) == 0 {
		return "", "", nil
	}
	ops, err := raise.Patch(obj, changes)
	if err != nil {
		return "", "", err
	}
	b, _ := json.Marshal(ops)
	if !o.cfg.Raise || ann[api.RaiseAnnotation] != "true" {
		return "", string(b), nil
	}
	if _, err := rc.Patch(ctx, wk.Name, types.JSONPatchType, b, metav1.PatchOptions{}); err != nil {
		return "", string(b), fmt.Errorf("patch %s/%s: %w", wk.Kind, wk.Name, err)
	}
	// Keep the first value of everything ever raised, so a restore can put it back.
	kept := map[string]string{}
	_ = json.Unmarshal([]byte(obj.GetAnnotations()[api.RaisedAnnotation]), &kept)
	var done []string
	for _, ch := range changes {
		key := "container/" + ch.Name
		if ch.Kind == eviction.EmptyDir {
			key = "volume/" + ch.Name
		}
		if _, ok := kept[key]; !ok {
			kept[key] = resource.NewQuantity(int64(ch.From), resource.BinarySI).String()
		}
		done = append(done, fmt.Sprintf("%s %s->%s", key,
			resource.NewQuantity(int64(ch.From), resource.BinarySI), resource.NewQuantity(int64(ch.To), resource.BinarySI)))
	}
	k, _ := json.Marshal(kept)
	m, _ := json.Marshal(map[string]any{"metadata": map[string]any{"annotations": map[string]any{api.RaisedAnnotation: string(k)}}})
	if _, err := rc.Patch(ctx, wk.Name, types.MergePatchType, m, metav1.PatchOptions{}); err != nil {
		return "", "", fmt.Errorf("record raised values on %s/%s: %w", wk.Kind, wk.Name, err)
	}
	o.raisedAt[wk] = now
	return "raised ephemeral storage: " + strings.Join(done, ", "), "", nil
}
