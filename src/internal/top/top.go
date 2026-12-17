// Package top is `unevict top`: one pass over the cluster that lists pods the kubelet evicted for
// local storage and pods closest to an ephemeral-storage limit, worst first.
package top

import (
	"context"
	"fmt"
	"io"
	"sort"
	"strconv"
	"sync"
	"text/tabwriter"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes"

	"github.com/quenchworks/unevict/src/internal/eviction"
	"github.com/quenchworks/unevict/src/internal/judge"
	"github.com/quenchworks/unevict/src/internal/stats"
)

// Row is one line: an eviction, or one limit and the use against it.
type Row struct {
	Namespace, Pod string
	Evicted        bool
	Check          judge.Check // for an eviction, Kind and Name come from the kubelet's message
	LimitText      string      // an eviction's limit as the kubelet printed it
}

// Rank turns pods and their nodes' summaries into rows: evictions first (node-pressure ones
// included, labelled), then every checked limit by how full it is.
func Rank(pods []corev1.Pod, nodes map[string]stats.Node) []Row {
	use := map[string]stats.Pod{}
	for _, n := range nodes {
		for _, p := range n.Pods {
			use[p.UID] = p
		}
	}
	var evicted, live []Row
	for i := range pods {
		p := &pods[i]
		if p.Status.Reason == "Evicted" {
			e := eviction.Parse(p.Status.Message)
			evicted = append(evicted, Row{Namespace: p.Namespace, Pod: p.Name, Evicted: true,
				Check: judge.Check{Kind: e.Kind, Name: e.Name}, LimitText: e.Limit})
			continue
		}
		u, ok := use[string(p.UID)]
		if !ok {
			continue
		}
		for _, c := range judge.Checks(p, u, nodes[p.Spec.NodeName].DedicatedImageFs) {
			live = append(live, Row{Namespace: p.Namespace, Pod: p.Name, Check: c})
		}
	}
	sort.SliceStable(live, func(i, j int) bool { return live[i].Check.Ratio() > live[j].Check.Ratio() })
	return append(evicted, live...)
}

// Run lists pods in namespace ("" for all), reads each node's summary and prints the first n rows.
func Run(ctx context.Context, kube kubernetes.Interface, namespace string, n int, w io.Writer) error {
	pods, err := kube.CoreV1().Pods(namespace).List(ctx, metav1.ListOptions{})
	if err != nil {
		return fmt.Errorf("list pods: %w", err)
	}
	names := map[string]bool{}
	for _, p := range pods.Items {
		if p.Spec.NodeName != "" && p.Status.Phase == corev1.PodRunning {
			names[p.Spec.NodeName] = true
		}
	}
	nodes, err := Summaries(ctx, kube, names)
	if err != nil {
		return err
	}
	rows := Rank(pods.Items, nodes)
	if len(rows) > n {
		rows = rows[:n]
	}
	tw := tabwriter.NewWriter(w, 0, 4, 2, ' ', 0)
	fmt.Fprintln(tw, "NAMESPACE\tPOD\tCHECK\tNAME\tEVICTED\tUSED\tLIMIT\tFULL")
	for _, r := range rows {
		if r.Evicted {
			fmt.Fprintf(tw, "%s\t%s\t%s\t%s\tyes\t\t%s\t\n", r.Namespace, r.Pod, r.Check.Kind, r.Check.Name, r.LimitText)
			continue
		}
		c := r.Check
		fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t\t%s\t%s\t%.0f%%\n", r.Namespace, r.Pod, c.Kind, c.Name, mib(c.Used), mib(c.Limit), c.Ratio()*100)
	}
	return tw.Flush()
}

func mib(b uint64) string { return strconv.FormatUint(b>>20, 10) + "Mi" }

// Summaries reads /stats/summary from each node through the API server's node proxy, 16 at a
// time. One unreachable node is skipped; it is an error only when none answers.
func Summaries(ctx context.Context, kube kubernetes.Interface, names map[string]bool) (map[string]stats.Node, error) {
	var (
		mu       sync.Mutex
		wg       sync.WaitGroup
		out      = map[string]stats.Node{}
		failures int
		lastErr  error
		sem      = make(chan struct{}, 16)
	)
	for nd := range names {
		wg.Add(1)
		sem <- struct{}{}
		go func() {
			defer func() { <-sem; wg.Done() }()
			b, err := kube.CoreV1().RESTClient().Get().AbsPath("/api/v1/nodes", nd, "proxy/stats/summary").DoRaw(ctx)
			var n stats.Node
			if err == nil {
				n, err = stats.Parse(b)
			}
			mu.Lock()
			defer mu.Unlock()
			if err != nil {
				failures++
				lastErr = fmt.Errorf("node %s: %w", nd, err)
				return
			}
			out[nd] = n
		}()
	}
	wg.Wait()
	if len(names) > 0 && failures == len(names) {
		return nil, lastErr
	}
	return out, nil
}
