# Roadmap

What comes next, in rough order. Each line is one change someone can pick up. Shipped changes are in
[CHANGELOG.md](CHANGELOG.md).

## Next

- **Metrics and alerts.** Prometheus metrics per workload and check, a ServiceMonitor and a PrometheusRule,
  as unoom has.
- **Node pressure causes.** For a node-pressure eviction, name what filled the node: image layers, other pods'
  write layers and logs, or emptyDir volumes, from the same stats summary.
- **CronJobs.** Raise the CronJob's job template, so the next run starts with the limit the last one needed.
- **Policy export.** A ValidatingAdmissionPolicy, Kyverno or Gatekeeper rule that keeps a raised limit from
  going back down.
