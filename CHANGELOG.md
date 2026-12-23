# Changelog

What changed in each release, newest first. Versions are MAJOR.MINOR.YYYYMMDDNN; a minor can ship more
than once in a day, and each line names the issue that tracked it. What comes next is in [ROADMAP.md](ROADMAP.md).

## 1.0 (2026-12-23)

- **One raise per real shortage.** A pod still running with the old limit during a rollout no longer triggers
  another raise when it is evicted. A raise is judged only on pods that had at least the current limit
  (#3).

## 1.0 (2026-12-17)

- **`unevict top`.** Storage evictions from pod status, named by the kubelet check behind each one (emptyDir
  `sizeLimit`, the pod's total limit, a container's limit, or node pressure), and current usage against each
  limit from the kubelet stats summary, with nothing installed (#1).
- **Operator.** One Deployment, no node agent, no host mounts: reads every node's `/stats/summary` through the
  API server's node proxy, rolls pods up to their workload, and writes a `StorageReport` per workload over a one
  hour window, with the check, the peak split into write layer, logs and volumes, and a suggested limit. An
  Event for each new eviction (#1).
- **Opt-in raises.** `unevict.quench-works.com/raise=true` on a workload or its Namespace raises
  `limits.ephemeral-storage` or the emptyDir `sizeLimit` in the pod template, by 1.5 or to the peak plus 25%,
  capped at 20Gi or the `max` annotation; each patch tests the value it read first; `restore=true` puts the first
  values back. Node-pressure evictions, bare Pods and Jobs are reported only. unevict never lowers a value and
  never removes a limit (#1).
- **Chart.** CRD, least-privilege RBAC (`operator.remediate=false` drops the patch rights) and a values
  schema (#1).
