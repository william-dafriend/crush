// Package metrics exposes Crush's Prometheus metrics and the listener
// that serves them.
package metrics

import (
	"github.com/prometheus/client_golang/prometheus"

	"github.com/charmbracelet/crush/internal/version"
)

// Namespace prefixes every Crush metric name.
const Namespace = "crush"

// Registry is the registry every Crush collector reports to. It carries
// only Crush's own metrics; runtime and Go collectors are not registered.
var Registry = prometheus.NewRegistry()

// buildInfo reports information about the running build. It is the only
// metric collected so far: the scaffolding future metrics register into.
var buildInfo = prometheus.NewGaugeVec(
	prometheus.GaugeOpts{
		Namespace: Namespace,
		Name:      "build_info",
		Help:      "Information about the running Crush build.",
	},
	[]string{"version", "commit", "build_id"},
)

func init() {
	buildInfo.WithLabelValues(version.Version, version.Commit, version.BuildID).Set(1)
	Registry.MustRegister(buildInfo)
}
