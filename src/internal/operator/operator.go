// Package operator is unevict's control loop: each tick it lists pods, records the kubelet's
// local-storage evictions and every running pod's use from /stats/summary, and keeps one
// StorageReport per workload. It has no node agent: the kubelet already measures what it evicts on.
package operator

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"strings"
	"time"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/client-go/dynamic"
	"k8s.io/client-go/kubernetes"

	api "github.com/quenchworks/unevict/src/api/v1alpha1"
	"github.com/quenchworks/unevict/src/internal/eviction"
	"github.com/quenchworks/unevict/src/internal/report"
	"github.com/quenchworks/unevict/src/internal/stats"
	"github.com/quenchworks/unevict/src/internal/top"
)

// Config is what the operator's flags set.
type Config struct {
	Interval time.Duration
	Raise    bool // false: never patch, only propose
	Report   report.Config
}

type workloadKey struct{ Namespace, Kind, Name string }

func (k workloadKey) String() string { return k.Namespace + "/" + k.Kind + "/" + k.Name }

var workloadGVR = map[string]schema.GroupVersionResource{
	"Deployment":  {Group: "apps", Version: "v1", Resource: "deployments"},
	"StatefulSet": {Group: "apps", Version: "v1", Resource: "statefulsets"},
	"DaemonSet":   {Group: "apps", Version: "v1", Resource: "daemonsets"},
	"ReplicaSet":  {Group: "apps", Version: "v1", Resource: "replicasets"},
	"Job":         {Group: "batch", Version: "v1", Resource: "jobs"},
	"Pod":         {Version: "v1", Resource: "pods"},
}

type operator struct {
	cfg       Config
	kube      kubernetes.Interface
	dyn       dynamic.Interface
	window    *report.Window
	seen      map[workloadKey]bool
	evictions map[workloadKey]uint64 // last written count, so an Event fires once per new eviction
	rsOwner   map[string]string
	raisedAt  map[workloadKey]time.Time // last raise; only pods created after it judge the next one
}

// Run reconciles every Interval until ctx ends.
func Run(ctx context.Context, cfg Config, kube kubernetes.Interface, dyn dynamic.Interface) error {
	o := &operator{cfg: cfg, kube: kube, dyn: dyn, window: report.New(cfg.Report),
		seen: map[workloadKey]bool{}, evictions: map[workloadKey]uint64{}, rsOwner: map[string]string{}, raisedAt: map[workloadKey]time.Time{}}
	t := time.NewTicker(cfg.Interval)
	defer t.Stop()
	for {
		if err := o.reconcile(ctx, time.Now()); err != nil {
			slog.Warn("reconcile", "err", err)
		}
		select {
		case <-ctx.Done():
			return nil
		case <-t.C:
		}
	}
}

func (o *operator) reconcile(ctx context.Context, now time.Time) error {
	pods, err := o.kube.CoreV1().Pods("").List(ctx, metav1.ListOptions{})
	if err != nil {
		return err
	}
	nodes := map[string]bool{}
	for _, p := range pods.Items {
		if p.Status.Phase == corev1.PodRunning && p.Spec.NodeName != "" {
			nodes[p.Spec.NodeName] = true
		}
	}
	summaries, err := top.Summaries(ctx, o.kube, nodes)
	if err != nil {
		slog.Warn("stats", "err", err) // evictions still count without stats
	}
	byUID := map[string]stats.Pod{}
	dedicated := map[string]bool{}
	for name, n := range summaries {
		dedicated[name] = n.DedicatedImageFs
		for _, sp := range n.Pods {
			byUID[sp.UID] = sp
		}
	}
	for i := range pods.Items {
		p := &pods.Items[i]
		evicted := p.Status.Phase == corev1.PodFailed && p.Status.Reason == "Evicted"
		use, sampled := byUID[string(p.UID)]
		if !evicted && !sampled {
			continue
		}
		wk, err := o.workload(ctx, p)
		if apierrors.IsNotFound(err) {
			continue // a pod outliving its deleted ReplicaSet, on its way out
		}
		if err != nil {
			slog.Warn("owner", "pod", p.Namespace+"/"+p.Name, "err", err)
			continue
		}
		o.seen[wk] = true
		if evicted {
			o.window.Evicted(now, wk.String(), string(p.UID), p.CreationTimestamp.Time, eviction.Parse(p.Status.Message))
		} else {
			o.window.Observe(now, wk.String(), p, use, dedicated[p.Spec.NodeName])
		}
	}
	if o.cfg.Raise {
		o.restoreAll(ctx)
	}
	for wk := range o.seen {
		st := o.window.Status(now, wk.String(), api.WorkloadRef{Kind: wk.Kind, Name: wk.Name})
		if len(st.Checks) == 0 && st.NodePressure == 0 {
			continue // no limit and no eviction: nothing to report
		}
		if st.Evictions > o.evictions[wk] {
			o.event(ctx, wk, corev1.EventTypeWarning, "EphemeralStorageEvicted",
				fmt.Sprintf("kubelet evicted %d pod(s) for local storage in the last %s; %s", st.Evictions, st.Window, st.Recommendation))
		}
		o.evictions[wk] = st.Evictions
		msg, proposed, err := o.remediate(ctx, now, wk, st)
		if err != nil {
			slog.Warn("raise", "workload", wk.String(), "err", err)
		}
		st.ProposedPatch = proposed
		if msg != "" {
			st.LastAction = &api.Action{Time: now.UTC().Format(time.RFC3339), Message: msg}
			o.event(ctx, wk, corev1.EventTypeNormal, "EphemeralStorageRaised", msg)
		}
		if err := o.writeReport(ctx, wk, st); err != nil {
			slog.Warn("report", "workload", wk.String(), "err", err)
		}
	}
	return nil
}

// workload names the pod's controller: a Deployment through its ReplicaSet, else the owner, else the pod.
func (o *operator) workload(ctx context.Context, p *corev1.Pod) (workloadKey, error) {
	ref := metav1.GetControllerOf(p)
	if ref == nil {
		return workloadKey{p.Namespace, "Pod", p.Name}, nil
	}
	if ref.Kind != "ReplicaSet" {
		return workloadKey{p.Namespace, ref.Kind, ref.Name}, nil
	}
	k := p.Namespace + "/" + ref.Name
	dep, ok := o.rsOwner[k]
	if !ok {
		rs, err := o.kube.AppsV1().ReplicaSets(p.Namespace).Get(ctx, ref.Name, metav1.GetOptions{})
		if err != nil {
			return workloadKey{}, err
		}
		if c := metav1.GetControllerOf(rs); c != nil && c.Kind == "Deployment" {
			dep = c.Name
		}
		o.rsOwner[k] = dep // ponytail: never evicted; one short string per ReplicaSet ever seen
	}
	if dep == "" {
		return workloadKey{p.Namespace, "ReplicaSet", ref.Name}, nil
	}
	return workloadKey{p.Namespace, "Deployment", dep}, nil
}

func reportName(wk workloadKey) string {
	n := strings.ToLower(wk.Kind) + "-" + wk.Name
	if len(n) > 253 {
		n = n[:253]
	}
	return n
}

// writeReport creates the StorageReport (owned by its workload, so it goes when the workload does) and
// writes its status through the status subresource.
func (o *operator) writeReport(ctx context.Context, wk workloadKey, st api.StorageReportStatus) error {
	rc := o.dyn.Resource(api.StorageReportResource).Namespace(wk.Namespace)
	name := reportName(wk)
	cur, err := rc.Get(ctx, name, metav1.GetOptions{})
	if apierrors.IsNotFound(err) {
		obj := &unstructured.Unstructured{Object: map[string]any{
			"apiVersion": api.GroupVersion.String(),
			"kind":       "StorageReport",
			"metadata": map[string]any{
				"name": name, "namespace": wk.Namespace,
				"labels": map[string]any{api.KindLabel: wk.Kind},
			},
		}}
		// ponytail: an owner kind outside workloadGVR (a custom controller) gets an ownerless report
		if gvr, ok := workloadGVR[wk.Kind]; ok {
			w, err := o.dyn.Resource(gvr).Namespace(wk.Namespace).Get(ctx, wk.Name, metav1.GetOptions{})
			if apierrors.IsNotFound(err) {
				return nil // an ownerless report for a deleted workload would never be cleaned up
			}
			if err == nil {
				obj.SetOwnerReferences([]metav1.OwnerReference{{APIVersion: w.GetAPIVersion(), Kind: w.GetKind(), Name: w.GetName(), UID: w.GetUID()}})
			}
		}
		if cur, err = rc.Create(ctx, obj, metav1.CreateOptions{}); err != nil {
			return err
		}
	} else if err != nil {
		return err
	}
	if st.LastAction == nil {
		if prev, ok, _ := unstructured.NestedMap(cur.Object, "status", "lastAction"); ok {
			st.LastAction = &api.Action{Time: fmt.Sprint(prev["time"]), Message: fmt.Sprint(prev["message"])}
		}
	}
	b, _ := json.Marshal(st)
	var m map[string]any
	if err := json.Unmarshal(b, &m); err != nil {
		return err
	}
	cur.Object["status"] = m
	_, err = rc.UpdateStatus(ctx, cur, metav1.UpdateOptions{})
	return err
}

func (o *operator) event(ctx context.Context, wk workloadKey, typ, reason, msg string) {
	now := metav1.Now()
	apiVersion := "apps/v1"
	switch wk.Kind {
	case "Job":
		apiVersion = "batch/v1"
	case "Pod":
		apiVersion = "v1"
	}
	_, err := o.kube.CoreV1().Events(wk.Namespace).Create(ctx, &corev1.Event{
		ObjectMeta:     metav1.ObjectMeta{GenerateName: strings.ToLower(wk.Name) + "-", Namespace: wk.Namespace},
		InvolvedObject: corev1.ObjectReference{APIVersion: apiVersion, Kind: wk.Kind, Name: wk.Name, Namespace: wk.Namespace},
		Type:           typ, Reason: reason, Message: msg,
		Source:         corev1.EventSource{Component: "unevict"},
		FirstTimestamp: now, LastTimestamp: now, Count: 1,
	}, metav1.CreateOptions{})
	if err != nil {
		slog.Warn("event", "workload", wk.String(), "reason", reason, "err", err)
	}
}
