package config

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/require"
)

// The list decodes from the crush.json key and keeps its priority order.
func TestSubagentModelsDecode(t *testing.T) {
	t.Parallel()

	var c Config
	require.NoError(t, json.Unmarshal([]byte(`{
		"subagent_models": [
			{"provider": "anthropic", "model": "claude-3-5-haiku"},
			{"provider": "openai", "model": "gpt-5-mini"}
		]
	}`), &c))

	require.Equal(t, []SelectedModel{
		{Provider: "anthropic", Model: "claude-3-5-haiku"},
		{Provider: "openai", Model: "gpt-5-mini"},
	}, c.SubagentModels)
}

// Entries that name no provider or no model cannot serve a request, so they
// are left out of the selection list.
func TestSubagentSelectionsSkipsIncompleteEntries(t *testing.T) {
	t.Parallel()

	c := &Config{SubagentModels: []SelectedModel{
		{Provider: "anthropic", Model: "claude-3-5-haiku"},
		{Provider: "", Model: "gpt-5-mini"},
		{Provider: "openai", Model: ""},
		{Provider: "openai", Model: "gpt-5-nano"},
	}}

	require.Equal(t, []SelectedModel{
		{Provider: "anthropic", Model: "claude-3-5-haiku"},
		{Provider: "openai", Model: "gpt-5-nano"},
	}, c.SubagentSelections())
}

// An empty configured list means subagents fall back to the parent's model.
func TestSubagentSelectionsWithNothingConfigured(t *testing.T) {
	t.Parallel()

	require.Nil(t, (&Config{}).SubagentSelections())
	require.Nil(t, (&Config{SubagentModels: []SelectedModel{{Provider: "openai"}}}).SubagentSelections())
}

// The returned slice is a copy, so a caller cannot edit the config through it.
func TestSubagentSelectionsReturnsACopy(t *testing.T) {
	t.Parallel()

	c := &Config{SubagentModels: []SelectedModel{{Provider: "openai", Model: "gpt-5-mini"}}}

	sel := c.SubagentSelections()
	sel[0] = SelectedModel{Provider: "anthropic", Model: "claude"}

	require.Equal(t, SelectedModel{Provider: "openai", Model: "gpt-5-mini"}, c.SubagentModels[0])
}

// A copy for writing carries the list without sharing its backing array.
func TestCloneForWriteClonesSubagentModels(t *testing.T) {
	t.Parallel()

	orig := &Config{SubagentModels: []SelectedModel{{Provider: "openai", Model: "gpt-5-mini"}}}
	clone := orig.cloneForWrite()
	clone.SubagentModels[0] = SelectedModel{Provider: "anthropic", Model: "claude"}

	require.Equal(t, SelectedModel{Provider: "openai", Model: "gpt-5-mini"}, orig.SubagentModels[0])
}
