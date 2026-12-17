// Package v1alpha1 is the unevict.quench-works.com/v1alpha1 API: the StorageReport the operator keeps per
// workload and the annotations that steer it. charts/unevict/crds holds the CustomResourceDefinition; keep the
// two in step.
package v1alpha1

// Group is the API group of every unevict resource.
const Group = "unevict.quench-works.com"

// RaiseAnnotation set to "true" on a Deployment, StatefulSet or DaemonSet (or on its Namespace) opts it into
// having limits.ephemeral-storage or an emptyDir sizeLimit raised to the fitted value when the kubelet evicted
// it, or it lives close to eviction. unevict never lowers a value and never removes a limit.
const RaiseAnnotation = Group + "/raise"

// MaxAnnotation caps every raise, as a quantity such as 20Gi, on the workload or its Namespace.
const MaxAnnotation = Group + "/max"

// RaisedAnnotation is where the operator keeps the first value of everything it raised, as a JSON map of
// "container/<name>" or "volume/<name>" to quantity, so a restore can put it back.
const RaisedAnnotation = Group + "/raised"

// RestoreAnnotation set to "true" on a workload the operator changed puts the first values back and drops the
// opt-in, so the operator leaves it alone afterwards.
const RestoreAnnotation = Group + "/restore"

// ExcludeContainersAnnotation lists, comma separated, containers the operator reports on but never changes.
const ExcludeContainersAnnotation = Group + "/exclude-containers"

// KindLabel on a StorageReport names the kind of workload it covers.
const KindLabel = Group + "/kind"
