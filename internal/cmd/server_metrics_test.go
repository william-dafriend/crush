package cmd

import (
	"testing"

	"github.com/charmbracelet/crush/internal/config"
	"github.com/stretchr/testify/require"
)

func TestMetricsListenAddr_EnvOverridesConfig(t *testing.T) {
	t.Setenv("CRUSH_METRICS_ADDR", "127.0.0.1:9090")
	cfg := &config.Config{Options: &config.Options{MetricsListenAddress: "127.0.0.1:8080"}}
	require.Equal(t, "127.0.0.1:9090", metricsListenAddr(cfg))
}

func TestMetricsListenAddr_FallsBackToConfig(t *testing.T) {
	t.Setenv("CRUSH_METRICS_ADDR", "")
	cfg := &config.Config{Options: &config.Options{MetricsListenAddress: "127.0.0.1:8080"}}
	require.Equal(t, "127.0.0.1:8080", metricsListenAddr(cfg))
}

func TestMetricsListenAddr_DisabledWhenUnset(t *testing.T) {
	t.Setenv("CRUSH_METRICS_ADDR", "")
	cfg := &config.Config{Options: &config.Options{}}
	require.Empty(t, metricsListenAddr(cfg))
}
