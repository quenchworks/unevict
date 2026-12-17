#!/usr/bin/env bash
# e2e on kind: the kubelet evicts the pods in examples/fill.yaml and `unevict top` must name each
# check; the operator must write a StorageReport and an Event per eviction, raise the opted-in
# Deployment in examples/raise.yaml exactly once, leave the other alone, and restore on request.
set -euo pipefail
name=${KIND_CLUSTER:-unevict-e2e}
export KUBECONFIG=${KUBECONFIG:-$(mktemp)}
kind get clusters | grep -qx "$name" || kind create cluster --name "$name"
kind export kubeconfig --name "$name" >/dev/null # also when CI created the cluster
[[ $(kubectl config current-context) == "kind-$name" ]] || { echo "not on kind-$name"; exit 1; }
kubectl create ns unevict-e2e --dry-run=client -o yaml | kubectl apply -f -
until kubectl -n unevict-e2e get sa default >/dev/null 2>&1; do sleep 1; done
kubectl apply -f examples/fill.yaml
for i in $(seq 1 60); do
  n=$(kubectl -n unevict-e2e get pods -o jsonpath='{range .items[*]}{.status.reason}{"\n"}{end}' | grep -c '^Evicted$' || true)
  [[ $n -ge 2 ]] && break
  sleep 5
done
out=$(bin/unevict top -n unevict-e2e)
echo "$out"
fail=0
grep -qE '^unevict-e2e +over-emptydir +emptyDir +cache +yes +64Mi' <<<"$out" || { echo "FAIL: emptyDir eviction"; fail=1; }
grep -qE '^unevict-e2e +over-container +pod +yes +64Mi' <<<"$out" || { echo "FAIL: pod-limit eviction"; fail=1; }
grep -qE '^unevict-e2e +steady +container +app +3[0-9]Mi +64Mi +[45][0-9]%' <<<"$out" || { echo "FAIL: steady pod not about half full"; fail=1; }
# The operator: one StorageReport per pod, naming the check that tripped, and one Event per eviction.
# over-container is evicted by the pod check; its container check shows only if a sample landed
# before the eviction, which depends on timing.
kubectl apply -f charts/unevict/crds/storagereports.yaml >/dev/null
kubectl wait --for=condition=Established crd/storagereports.unevict.quench-works.com --timeout=60s >/dev/null
bin/unevict operator --interval 5s > "${TMPDIR:-/tmp}/unevict-e2e-operator.log" 2>&1 &
op=$!
trap 'kill $op 2>/dev/null || true' EXIT
for i in $(seq 1 24); do
  [[ $(kubectl -n unevict-e2e get sr --no-headers 2>/dev/null | wc -l) -ge 3 ]] && break
  sleep 5
done
sr=$(kubectl -n unevict-e2e get sr -o custom-columns=N:.metadata.name,E:.status.evictions,R:.status.recommendation --no-headers)
echo "$sr"
grep -qE '^pod-over-emptydir +1 +raise emptyDir cache$' <<<"$sr" || { echo "FAIL: report for the emptyDir eviction"; fail=1; }
grep -qE '^pod-over-container +1 +raise (container app, )?pod$' <<<"$sr" || { echo "FAIL: report for the pod-limit eviction"; fail=1; }
grep -qE '^pod-steady +0 +within limits$' <<<"$sr" || { echo "FAIL: report for the steady pod"; fail=1; }
[[ $(kubectl -n unevict-e2e get events --field-selector reason=EphemeralStorageEvicted --no-headers | wc -l) -eq 2 ]] || { echo "FAIL: one EphemeralStorageEvicted event per eviction"; fail=1; }
# The opt-in raise: writer is raised once and stays; watcher only gets a proposed patch.
kubectl apply -f examples/raise.yaml >/dev/null
lim() { kubectl -n unevict-e2e get deploy "$1" -o jsonpath='{.spec.template.spec.containers[0].resources.limits.ephemeral-storage}'; }
for i in $(seq 1 36); do [[ $(lim writer) != 64Mi ]] && break; sleep 5; done
sleep 60 # long enough for the replaced pod's eviction to be seen; it must not raise again
[[ $(lim writer) == 101Mi ]] || { echo "FAIL: writer limit $(lim writer), want 101Mi"; fail=1; }
[[ $(lim watcher) == 64Mi ]] || { echo "FAIL: watcher changed without opting in"; fail=1; }
[[ $(kubectl -n unevict-e2e get deploy writer -o jsonpath='{.metadata.annotations.unevict\.quench-works\.com/raised}') == '{"container/app":"64Mi"}' ]] || { echo "FAIL: raised annotation"; fail=1; }
[[ -n $(kubectl -n unevict-e2e get sr deployment-watcher -o jsonpath='{.status.proposedPatch}') ]] || { echo "FAIL: no proposed patch for watcher"; fail=1; }
# Restore: the first value comes back, request included, and the opt-in is gone.
kubectl -n unevict-e2e annotate deploy writer unevict.quench-works.com/restore=true >/dev/null
for i in $(seq 1 24); do [[ $(lim writer) == 64Mi ]] && break; sleep 5; done
[[ $(lim writer) == 64Mi ]] || { echo "FAIL: restore left writer at $(lim writer)"; fail=1; }
[[ $(kubectl -n unevict-e2e get deploy writer -o jsonpath='{.spec.template.spec.containers[0].resources.requests.ephemeral-storage}') == 64Mi ]] || { echo "FAIL: restore left the request"; fail=1; }
left=$(kubectl -n unevict-e2e get deploy writer -o go-template='{{range $k, $v := .metadata.annotations}}{{$k}}{{"\n"}}{{end}}' | grep '^unevict\.' || true)
[[ -z $left ]] || { echo "FAIL: annotations left after restore: $left"; fail=1; }
[[ $fail == 0 ]] && echo "E2E PASS"
exit $fail
