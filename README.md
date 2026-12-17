# unevict

**English** · [العربية](README.ar.md) · [Español](README.es.md)

unevict finds Kubernetes pods that the kubelet evicted for local ephemeral storage, or is about to evict, tells you which workloads they belong to and what fills the disk, and, where you opt in, raises the limit.

A pod with `limits.ephemeral-storage` or an `emptyDir.sizeLimit` is evicted, with no grace period, the moment its write layer, logs or emptyDir volumes pass the limit. The pod ends `Failed` with reason `Evicted`, its controller starts a new one, and the next fill does it again. The kubelet already measures every byte it judges; unevict reads those numbers, joins them with the pods that own them, and turns them into a per-workload answer: evicted or close to it, by which check, what filled it, and the limit that would fit.

It is the disk sibling of [unthrottle](https://github.com/quenchworks/unthrottle) (CPU) and [unoom](https://github.com/quenchworks/unoom) (memory), and part of the [QuenchWorks](https://quench-works.com) tools.

## How it works

One operator Deployment, with no node agent, no host mounts and no privileges. Every 30 seconds it:

1. lists pods, and records each one the kubelet evicted with the check its message names;
2. reads every node's `/stats/summary` through the API server's node proxy: per container the write layer and logs, per pod each emptyDir volume;
3. rolls pods up to their Deployment, StatefulSet, DaemonSet or Job, and judges each over a one hour window;
4. writes one `StorageReport` per workload, and an Event for each new eviction.

The kubelet runs three checks in a fixed order and evicts on the first that trips:

| Check | Limit | What counts |
|---|---|---|
| `emptyDir` | the volume's `sizeLimit` | that volume |
| `pod` | the sum of the containers' `limits.ephemeral-storage` | every container plus every emptyDir |
| `container` | the container's `limits.ephemeral-storage` | its write layer and logs |

The pod check counts emptyDir volumes and the container check does not, so a pod with one container and a cache volume usually trips the pod check first. Each report names the check, splits the peak into write layer, logs and volumes, and gives a **suggested limit**: 1.5 times the current one, or the peak plus 25%, whichever is more, rounded up to a MiB and capped at 20Gi.

A check counts as **close to eviction** when its peak reached 90% of the limit inside the window. A node-pressure eviction (`The node was low on resource: ephemeral-storage`) is counted apart: the pod was within its limits and the node ran out, so there is no limit to raise.

## Try it

The image and chart publish with the first release. Until then, run the operator from a checkout against your current kube context:

```bash
make build
kubectl apply -f charts/unevict/crds/storagereports.yaml
bin/unevict operator
kubectl get storagereports -A
```

```
NAME                 KIND         WORKLOAD         EVICTIONS   USED   NODEPRESSURE   RECOMMENDATION             UPDATED
pod-over-container   Pod          over-container   1           150%                  raise container app, pod   1s
pod-over-emptydir    Pod          over-emptydir    1           150%                  raise emptyDir cache       1s
pod-steady           Pod          steady           0           50%                   within limits              1s
```

`unevict top` gives the current picture with nothing installed:

```bash
bin/unevict top -n unevict-e2e
# NAMESPACE    POD             CHECK      NAME   EVICTED  USED  LIMIT  FULL
# unevict-e2e  over-emptydir   emptyDir   cache  yes            64Mi
# unevict-e2e  steady          container  app             32Mi  64Mi   50%
```

## Raising a limit

Nothing changes until a workload opts in:

```bash
kubectl annotate deploy/api unevict.quench-works.com/raise=true
kubectl annotate deploy/api unevict.quench-works.com/max=8Gi   # optional cap
# later, to put the first values back and leave the workload alone:
kubectl annotate deploy/api unevict.quench-works.com/restore=true
```

The operator patches the pod template of a Deployment, StatefulSet or DaemonSet: `limits.ephemeral-storage` for the container and pod checks, `sizeLimit` for the emptyDir check. Each replace is preceded by a test of the value it read, so a limit someone changed in the meantime fails the patch instead of being overwritten. A request equal to the limit moves with it. The first values go into `unevict.quench-works.com/raised`, and `restore` puts them back. A raise is judged again only on pods created after it, so the eviction it answered never raises twice.

Annotating a Namespace opts in every workload there that does not set the key itself; `raise: "false"` on a workload opts it out. `unevict.quench-works.com/exclude-containers: istio-proxy` keeps a sidecar out. Without the opt-in, each report carries `proposedPatch`: the JSON patch the operator would apply. A bare Pod or a Job is reported only, since ephemeral storage cannot be changed on a running pod. unevict never lowers a value and never removes a limit.

## Chart values

| Value | Default | Meaning |
|---|---|---|
| `operator.interval` | `30s` | How often the kubelet stats are read |
| `operator.window` | `1h` | History a judgement uses |
| `operator.threshold` | `0.9` | Share of a limit a peak must reach to count as close to eviction |
| `operator.raiseFactor` | `1.5` | Multiplier per raise |
| `operator.headroom` | `0.25` | A raise also covers the peak plus this share |
| `operator.max` | `20Gi` | Cap on any raise |
| `operator.remediate` | `true` | Grant patch rights for opt-in raises; `false` reports and proposes only |

The operator's RBAC is `nodes/proxy` get, pods and namespaces read, events create, its own StorageReports, and, with `remediate`, list and patch on Deployments, StatefulSets and DaemonSets.

## Develop

```bash
make help        # every target
make check       # gofmt, vet, tests, CVE scan, chart lint
make e2e         # kind: evictions, reports, events, one raise, restore
make kind-down
```

```
src/cmd/unevict          entrypoint
src/api/v1alpha1         StorageReport types and annotations
src/internal/eviction    the kubelet's eviction messages
src/internal/stats       /stats/summary parser
src/internal/judge       the three checks per pod
src/internal/report      sliding window and StorageReport status
src/internal/raise       raise sizing and the JSON patch
src/internal/operator    the loop, raises and restore
src/internal/top         unevict top
charts/unevict           Helm chart, CRD in crds/
examples/                pods the kubelet evicts, Deployments for the raise
hack/                    e2e assertions, release version counter
```

[DESIGN.md](DESIGN.md) records the kubelet behaviour unevict is built on, checked against Kubernetes v1.37.4.

## License

[MIT](LICENSE)
