package agent

import (
	"context"
	"errors"
	"testing"

	"github.com/charmbracelet/crush/internal/config"
	"github.com/stretchr/testify/require"
)

func TestSubagentCandidates(t *testing.T) {
	t.Parallel()

	large := config.SelectedModel{Provider: "mock", Model: "mock-reasoner"}
	cfg := &config.Config{
		Models: map[config.SelectedModelType]config.SelectedModel{
			config.SelectedModelTypeLarge: large,
		},
		SubagentModels: []config.SelectedModel{
			{Provider: "other", Model: "other-model"},
			large,
			{Provider: "mock", Model: "mock-model"},
		},
	}

	tests := []struct {
		name      string
		parent    config.SelectedModel
		wantFirst config.SelectedModel
		wantLen   int
	}{
		{
			name:      "a pinned parent leads the list",
			parent:    config.SelectedModel{Provider: "mock", Model: "mock-model"},
			wantFirst: config.SelectedModel{Provider: "mock", Model: "mock-model"},
			wantLen:   3,
		},
		{
			name:      "an unpinned parent falls back to the large model",
			parent:    config.SelectedModel{},
			wantFirst: large,
			wantLen:   3,
		},
		{
			name:      "a parent on the large model dedupes",
			parent:    large,
			wantFirst: large,
			wantLen:   3,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			candidates := SubagentCandidates(cfg, tt.parent)
			require.Len(t, candidates, tt.wantLen)
			require.Equal(t, tt.wantFirst, candidates[0])
			seen := map[string]bool{}
			for _, sel := range candidates {
				key := sel.Provider + "/" + sel.Model
				require.False(t, seen[key], "candidate %s appears twice", key)
				seen[key] = true
			}
		})
	}
}

func TestSubagentCandidatesEmpty(t *testing.T) {
	t.Parallel()
	cfg := &config.Config{}
	require.Empty(t, SubagentCandidates(cfg, config.SelectedModel{}))
}

func TestFirstSelector(t *testing.T) {
	t.Parallel()
	large := config.SelectedModel{Provider: "mock", Model: "mock-reasoner"}
	cfg := &config.Config{
		Models: map[config.SelectedModelType]config.SelectedModel{
			config.SelectedModelTypeLarge: large,
		},
		SubagentModels: []config.SelectedModel{
			{Provider: "other", Model: "other-model"},
		},
	}
	s := firstSelector{cfg: config.NewTestStore(cfg)}

	sel, refusal, err := s.Select(t.Context(), SubagentTask{Parent: config.SelectedModel{Provider: "other", Model: "other-model"}})
	require.NoError(t, err)
	require.Empty(t, refusal)
	require.Equal(t, config.SelectedModel{Provider: "other", Model: "other-model"}, sel)

	sel, refusal, err = s.Select(t.Context(), SubagentTask{})
	require.NoError(t, err)
	require.Empty(t, refusal)
	require.Equal(t, large, sel)
}

func TestFirstSelectorNoCandidates(t *testing.T) {
	t.Parallel()
	s := firstSelector{cfg: config.NewTestStore(&config.Config{})}
	_, refusal, err := s.Select(t.Context(), SubagentTask{})
	require.NoError(t, err)
	require.Equal(t, "no subagent model is configured", refusal)
}

// fakeSelector returns a fixed selection or refusal for the seam test.
type fakeSelector struct {
	sel     config.SelectedModel
	refusal string
	err     error
}

func (f fakeSelector) Select(_ context.Context, _ SubagentTask) (config.SelectedModel, string, error) {
	return f.sel, f.refusal, f.err
}

func TestSelectSubagentModelUsesSelector(t *testing.T) {
	t.Parallel()
	c, _ := newOverrideTestCoordinator(t)

	c.selector = fakeSelector{sel: config.SelectedModel{Provider: "other", Model: "other-model"}}
	sel, refusal := c.selectSubagentModel(t.Context(), SubagentTask{})
	require.Empty(t, refusal)
	require.Equal(t, config.SelectedModel{Provider: "other", Model: "other-model"}, sel)

	c.selector = fakeSelector{sel: config.SelectedModel{Provider: "nope", Model: "x"}}
	sel, refusal = c.selectSubagentModel(t.Context(), SubagentTask{})
	require.Empty(t, sel)
	require.Contains(t, refusal, `provider "nope" is not available`)

	c.selector = fakeSelector{refusal: "pick another model"}
	_, refusal = c.selectSubagentModel(t.Context(), SubagentTask{})
	require.Equal(t, "pick another model", refusal)

	c.selector = fakeSelector{err: errors.New("boom")}
	_, refusal = c.selectSubagentModel(t.Context(), SubagentTask{})
	require.Contains(t, refusal, "failed to select a subagent model: boom")
}
