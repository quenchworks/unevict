# unevict: design

unevict finds Kubernetes pods that the kubelet evicts for local ephemeral storage, or is about to,
tells you which workloads they belong to and what fills the disk, and, where you opt in, raises the
limit. It is the disk sibling of unthrottle (CPU) and unoom (memory).

## What the kubelet does (v1.37.4, pkg/kubelet/eviction)

`localStorageEviction` runs every eviction pass and evicts a pod, with reason `Evicted` and an
immediate grace period, on the first of three checks that trips:

| check | message (helpers.go) | limit it compares against |
|---|---|---|
| emptyDir | `Usage of EmptyDir volume %q exceeds the limit %q.` | `emptyDir.sizeLimit` |
| pod | `Pod ephemeral local storage usage exceeds the total limit of containers %s.` | sum of `limits.ephemeral-storage` |
| container | `Container %s exceeded its local ephemeral storage limit %q.` | the container's `limits.ephemeral-storage` |

Node-pressure evictions (`The node was low on resource: ephemeral-storage.`) are a different
problem: the pod was within its limits and the node ran out. unevict reports them, never raises a
limit for them.

## Data, with no DaemonSet

The kubelet already measures what it evicts on. `GET /api/v1/nodes/<node>/proxy/stats/summary`
(stats/v1alpha1) gives, per pod, `ephemeral-storage.usedBytes` (containers plus emptyDir-backed
volumes), per container `rootfs.usedBytes` (write layer) and `logs.usedBytes`, and per volume
`usedBytes`. So unevict is one operator Deployment (one replica: the window lives in memory), no node agent, no
host mounts, no privileges: RBAC `nodes/proxy` get, pods and events read, workloads patch for the
opt-in.

## What it reports

Per workload (Deployment, StatefulSet, DaemonSet, Job, owner of a bare ReplicaSet), in a
`StorageReport` like unoom's MemoryReport:

- evictions in the window, with which check tripped and the limit named in the message;
- peak usage against the limit, as a percentage, split into write layer, logs and each emptyDir,
  so "the logs fill it" and "a cache in /tmp fills it" read differently;
- **close to eviction**: usage at or above 90% of a limit over the window (flag);
- the limit that would fit: unoom's rule, the limit times 1.5 or the peak plus 25%, whichever is
  more, rounded up to a MiB and capped at 20Gi.

## Opt-in remediation

Annotation `unevict.quench-works.com/raise: "true"` on the workload (or namespace label, like
unoom). On an evicted or close-to-eviction container it raises `limits.ephemeral-storage` (and the
request when the request equals the limit), or `emptyDir.sizeLimit` for the volume check, to the
fitted value, never above `unevict.quench-works.com/max` (default 20Gi), never down. Events and the
report say what changed and why. A policy export (ValidatingAdmissionPolicy, Kyverno, Gatekeeper)
keeps a raised value from being lowered again, as unoom does.

## Out of scope for 1.0

- Node DiskPressure root causes (image garbage collection, other pods): reported, not fixed.
- Persistent volumes: they are not ephemeral storage.

## Layout

Copied from unoom: `src/cmd/unevict`, `src/api/v1alpha1`, `src/internal/{operator,stats,policy,
telemetry,report,cli}`, `charts/unevict`, `examples/` (a pod that fills /tmp past its limit),
`hack/{e2e.sh,next-version.sh}`, Makefile, CI and signed release workflows, README in en/es/ar.

## Checks before 1.0

- kind e2e: a writer pod evicted by each of the three checks; the report names the right check;
  the opt-in raise stops the next eviction; a node-pressure eviction is reported and not raised.
- unit tests on the eviction-message parser against the three format strings above.
