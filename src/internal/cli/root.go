// Package cli is the unevict command tree.
package cli

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"time"

	"github.com/spf13/cobra"
	"k8s.io/apimachinery/pkg/api/resource"
	"k8s.io/client-go/dynamic"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/rest"
	"k8s.io/client-go/tools/clientcmd"

	"github.com/quenchworks/unevict/src/internal/operator"
	"github.com/quenchworks/unevict/src/internal/top"
)

// Version is stamped at build time with -ldflags "-X github.com/quenchworks/unevict/src/internal/cli.Version=...".
var Version = "dev"

var errInvalidTopFlags = errors.New("--limit must be positive")

// Execute runs the command tree and returns the process exit code: 0 ok, 1 runtime error, 2 usage.
func Execute(ctx context.Context) int {
	root := &cobra.Command{
		Use:           "unevict",
		Short:         "Find Kubernetes pods evicted for, or close to, their ephemeral-storage limits",
		SilenceUsage:  true,
		SilenceErrors: true,
		PersistentPreRunE: func(cmd *cobra.Command, _ []string) error {
			lvl, _ := cmd.Flags().GetString("log-level")
			var l slog.Level
			if err := l.UnmarshalText([]byte(lvl)); err != nil {
				return usageError{fmt.Errorf("--log-level: %w", err)}
			}
			slog.SetDefault(slog.New(slog.NewJSONHandler(os.Stderr, &slog.HandlerOptions{Level: l})))
			return nil
		},
	}
	root.PersistentFlags().String("log-level", env("LOG_LEVEL", "info"), "debug, info, warn or error")
	root.AddCommand(topCmd(), operatorCmd(), &cobra.Command{
		Use: "version", Short: "Print the version", Args: cobra.NoArgs,
		Run: func(cmd *cobra.Command, _ []string) { fmt.Fprintln(cmd.OutOrStdout(), Version) },
	})
	if err := root.ExecuteContext(ctx); err != nil {
		fmt.Fprintln(os.Stderr, "error:", err)
		if _, ok := err.(usageError); ok {
			return 2
		}
		return 1
	}
	return 0
}

type usageError struct{ error }

func topCmd() *cobra.Command {
	var (
		namespace string
		n         int
	)
	c := &cobra.Command{
		Use:   "top",
		Short: "List pods evicted for local storage, then the ephemeral-storage limits closest to full; no install needed",
		Long: "top reads every pod's status (kubelet evictions and their messages) and every node's /stats/summary\n" +
			"through the API server, sets each pod's use against the limits the kubelet enforces (emptyDir\n" +
			"sizeLimit, the pod's summed limits.ephemeral-storage, each container's), and prints evictions first,\n" +
			"then limits by how full they are. It needs list on pods and get on nodes/proxy.",
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			if n <= 0 {
				return usageError{errInvalidTopFlags}
			}
			kube, err := client()
			if err != nil {
				return err
			}
			return top.Run(cmd.Context(), kube, namespace, n, cmd.OutOrStdout())
		},
	}
	c.Flags().StringVarP(&namespace, "namespace", "n", "", "only this namespace (default all)")
	c.Flags().IntVar(&n, "limit", 20, "rows to print")
	return c
}

func env(k, def string) string {
	if v := os.Getenv(k); v != "" {
		return v
	}
	return def
}

// restConfig uses the in-cluster service account, or KUBECONFIG / ~/.kube/config outside a cluster.
func restConfig() (*rest.Config, error) {
	cfg, err := rest.InClusterConfig()
	if err != nil {
		cfg, err = clientcmd.NewNonInteractiveDeferredLoadingClientConfig(clientcmd.NewDefaultClientConfigLoadingRules(), nil).ClientConfig()
		if err != nil {
			return nil, fmt.Errorf("kubernetes config: %w", err)
		}
	}
	cfg.UserAgent = "unevict/" + Version
	return cfg, nil
}

func client() (kubernetes.Interface, error) {
	cfg, err := restConfig()
	if err != nil {
		return nil, err
	}
	return kubernetes.NewForConfig(cfg)
}

func operatorCmd() *cobra.Command {
	var cfg operator.Config
	var max string
	cmd := &cobra.Command{
		Use:   "operator",
		Short: "Keep a StorageReport per workload from kubelet stats and evictions",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			if cfg.Report.Threshold <= 0 || cfg.Report.Threshold > 1 {
				return usageError{fmt.Errorf("--threshold must be in (0, 1], got %v", cfg.Report.Threshold)}
			}
			if max != "" {
				q, err := resource.ParseQuantity(max)
				if err != nil {
					return usageError{fmt.Errorf("--max: %w", err)}
				}
				cfg.Report.Max = uint64(q.Value())
			}
			rc, err := restConfig()
			if err != nil {
				return err
			}
			kube, err := kubernetes.NewForConfig(rc)
			if err != nil {
				return err
			}
			dyn, err := dynamic.NewForConfig(rc)
			if err != nil {
				return err
			}
			slog.Info("operator starting", "version", Version, "interval", cfg.Interval, "window", cfg.Report.Span)
			return operator.Run(cmd.Context(), cfg, kube, dyn)
		},
	}
	f := cmd.Flags()
	f.DurationVar(&cfg.Interval, "interval", 30*time.Second, "how often to read kubelet stats")
	f.BoolVar(&cfg.Raise, "raise", true, "patch workloads annotated raise=true; false only proposes")
	f.DurationVar(&cfg.Report.Span, "window", time.Hour, "history a judgement uses")
	f.Float64Var(&cfg.Report.Threshold, "threshold", 0.9, "share of a limit that counts as close to eviction")
	f.Float64Var(&cfg.Report.Factor, "raise-factor", 1.5, "multiplier per raise")
	f.Float64Var(&cfg.Report.Headroom, "headroom", 0.25, "a raise also covers the peak plus this share")
	f.StringVar(&max, "max", "20Gi", "cap on any suggested or raised value")
	return cmd
}
