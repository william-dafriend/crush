package agent

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/charmbracelet/crush/internal/config"
	"github.com/charmbracelet/crush/internal/csync"
	"github.com/stretchr/testify/require"
)

// recordingJudge stands in for the one-shot pick so the selection path can be
// observed without a language model.
type recordingJudge struct {
	reply string
	err   error
	calls int
	seen  []config.SelectedModel
}

func (j *recordingJudge) judge(_ context.Context, _ SubagentTask, candidates []config.SelectedModel) (string, error) {
	j.calls++
	j.seen = candidates
	return j.reply, j.err
}

// newSubagentTestCoordinator returns a coordinator against overrideTestConfig
// with the given subagent models configured.
func newSubagentTestCoordinator(t *testing.T, sels ...config.SelectedModel) *coordinator {
	t.Helper()
	c, _ := newOverrideTestCoordinator(t)
	c.cfg.Config().SubagentModels = sels
	return c
}

// With no subagent models configured, the auto selector reproduces today's
// behavior: the parent's pinned model, else the configured large model.
func TestAutoSelectorWithoutEntries(t *testing.T) {
	t.Parallel()
	c := newSubagentTestCoordinator(t)
	s := autoSelector{cfg: c.cfg, coord: c}

	sel, refusal, err := s.Select(t.Context(), SubagentTask{})
	require.NoError(t, err)
	require.Empty(t, refusal)
	require.Equal(t, c.mainModels().Large.ModelCfg, sel)
}

// The list is read per call, so entries added after the coordinator was built
// reach the next dispatch.
func TestAutoSelectorReadsListPerCall(t *testing.T) {
	t.Parallel()
	c := newSubagentTestCoordinator(t)
	c.selector = autoSelector{cfg: c.cfg, coord: c}

	sel, refusal := c.selectSubagentModel(t.Context(), SubagentTask{Parent: c.mainModels().Large.ModelCfg})
	require.Empty(t, refusal)
	require.Equal(t, c.mainModels().Large.ModelCfg, sel)

	c.cfg.Config().SubagentModels = []config.SelectedModel{{Provider: "other", Model: "other-model"}}
	require.Len(t, SubagentCandidates(c.cfg.Config(), config.SelectedModel{}), 2)

	// The judge cannot reach its model here, so the dispatch stays on the
	// first candidate rather than failing.
	sel, refusal = c.selectSubagentModel(t.Context(), SubagentTask{Prompt: "refactor the parser"})
	require.Empty(t, refusal)
	require.Equal(t, c.mainModels().Large.ModelCfg, sel)
}

// A judge that cannot run leaves the dispatch on the first candidate instead
// of failing it.
func TestAutoSelectorFallsBackWhenTheJudgeCannotRun(t *testing.T) {
	t.Parallel()
	c := newSubagentTestCoordinator(t,
		config.SelectedModel{Provider: "other", Model: "other-model"},
		config.SelectedModel{Provider: "mock", Model: "mock-model"},
	)
	s := autoSelector{cfg: c.cfg, coord: c}

	// The small model points at a port nothing listens on, so the pick fails.
	sel, refusal, err := s.Select(t.Context(), SubagentTask{Prompt: "refactor the parser"})
	require.NoError(t, err)
	require.Empty(t, refusal)
	require.Equal(t, c.mainModels().Large.ModelCfg, sel)
}

// One servable candidate needs no judge call.
func TestTaskSelectorSkipsJudgeForOneCandidate(t *testing.T) {
	t.Parallel()
	c := newSubagentTestCoordinator(t, config.SelectedModel{Provider: "other", Model: "other-model"})
	j := &recordingJudge{}
	s := taskSelector{cfg: c.cfg, coord: c, judge: j.judge}

	sel, refusal, err := s.Select(t.Context(), SubagentTask{
		Parent: config.SelectedModel{Provider: "other", Model: "other-model"},
	})
	require.NoError(t, err)
	require.Empty(t, refusal)
	require.Equal(t, config.SelectedModel{Provider: "other", Model: "other-model"}, sel)
	require.Zero(t, j.calls, "the judge is only asked when there is a choice")
}

// The judge picks among the servable candidates, in provider/model form.
func TestTaskSelectorJudgePick(t *testing.T) {
	t.Parallel()
	c := newSubagentTestCoordinator(t,
		config.SelectedModel{Provider: "other", Model: "other-model"},
		config.SelectedModel{Provider: "mock", Model: "mock-model"},
	)
	j := &recordingJudge{reply: "other/other-model"}
	s := taskSelector{cfg: c.cfg, coord: c, judge: j.judge}

	sel, refusal, err := s.Select(t.Context(), SubagentTask{Prompt: "refactor the parser"})
	require.NoError(t, err)
	require.Empty(t, refusal)
	require.Equal(t, config.SelectedModel{Provider: "other", Model: "other-model"}, sel)
	require.Equal(t, 1, j.calls)
	require.Len(t, j.seen, 3, "the parent's model and both entries are offered")
}

// A reply naming no candidate, and a failed call, both fall back to the first
// servable candidate rather than refusing the dispatch.
func TestTaskSelectorFallsBackOnUnusableReply(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name  string
		judge recordingJudge
	}{
		{name: "a reply naming no candidate", judge: recordingJudge{reply: "gpt-9-ultra"}},
		{name: "a failed call", judge: recordingJudge{err: errors.New("judge unavailable")}},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			c := newSubagentTestCoordinator(t,
				config.SelectedModel{Provider: "other", Model: "other-model"},
			)
			j := &recordingJudge{reply: tt.judge.reply, err: tt.judge.err}
			s := taskSelector{cfg: c.cfg, coord: c, judge: j.judge}

			sel, refusal, err := s.Select(t.Context(), SubagentTask{})
			require.NoError(t, err)
			require.Empty(t, refusal)
			require.Equal(t, c.mainModels().Large.ModelCfg, sel)
		})
	}
}

// A candidate the catalog cannot serve is kept out of the judge's list.
func TestTaskSelectorFiltersUnavailableCandidates(t *testing.T) {
	t.Parallel()
	c := newSubagentTestCoordinator(t,
		config.SelectedModel{Provider: "nope", Model: "gone"},
		config.SelectedModel{Provider: "mock", Model: "mock-model"},
	)
	j := &recordingJudge{reply: "mock/mock-model"}
	s := taskSelector{cfg: c.cfg, coord: c, judge: j.judge}

	sel, refusal, err := s.Select(t.Context(), SubagentTask{})
	require.NoError(t, err)
	require.Empty(t, refusal)
	require.Equal(t, config.SelectedModel{Provider: "mock", Model: "mock-model"}, sel)
	require.Len(t, j.seen, 2, "the unavailable model is not offered")
}

func TestTaskSelectorNoCandidates(t *testing.T) {
	t.Parallel()
	c := newSubagentTestCoordinator(t, config.SelectedModel{Provider: "other", Model: "other-model"})
	c.cfg.Config().Models = nil
	c.cfg.Config().SubagentModels = nil
	s := taskSelector{cfg: c.cfg, coord: c}

	_, refusal, err := s.Select(t.Context(), SubagentTask{})
	require.NoError(t, err)
	require.Equal(t, "no subagent model is configured", refusal)
}

// Nothing servable is reported by the caller's validation, not by the judge.
func TestTaskSelectorWithNothingServable(t *testing.T) {
	t.Parallel()
	c := newSubagentTestCoordinator(t, config.SelectedModel{Provider: "nope", Model: "gone"})
	c.cfg.Config().Models = nil
	j := &recordingJudge{reply: "nope/gone"}
	s := taskSelector{cfg: c.cfg, coord: c, judge: j.judge}

	sel, refusal, err := s.Select(t.Context(), SubagentTask{})
	require.NoError(t, err)
	require.Empty(t, refusal)
	require.Equal(t, config.SelectedModel{Provider: "nope", Model: "gone"}, sel)
	require.Zero(t, j.calls)
}

func TestMatchJudgeReply(t *testing.T) {
	t.Parallel()

	cands := []config.SelectedModel{
		{Provider: "mock", Model: "mock-reasoner"},
		{Provider: "other", Model: "other-model"},
	}

	tests := []struct {
		reply string
		want  config.SelectedModel
		ok    bool
	}{
		{reply: "other/other-model", want: cands[1], ok: true},
		{reply: "OTHER/OTHER-MODEL", want: cands[1], ok: true},
		{reply: "other-model", want: cands[1], ok: true},
		{reply: "`other/other-model`", want: cands[1], ok: true},
		{reply: "\n\nother-model\n", want: cands[1], ok: true},
		{reply: "I would pick other-model because it is fastest", ok: false},
		{reply: "nope/nope", ok: false},
		{reply: "", ok: false},
		{reply: "   \n", ok: false},
	}

	for _, tt := range tests {
		t.Run(tt.reply, func(t *testing.T) {
			t.Parallel()
			sel, ok := matchJudgeReply(tt.reply, cands)
			require.Equal(t, tt.ok, ok)
			if tt.ok {
				require.Equal(t, tt.want, sel)
			}
		})
	}
}

func TestJudgeUserPrompt(t *testing.T) {
	t.Parallel()

	prompt := judgeUserPrompt(SubagentTask{
		Label:    "review",
		Prompt:   "  read the diff and report risks  ",
		ReadOnly: true,
	}, []config.SelectedModel{{Provider: "mock", Model: "mock-reasoner"}})

	require.Contains(t, prompt, "Label: review")
	require.Contains(t, prompt, "read the diff and report risks")
	require.Contains(t, prompt, "The subagent is read-only.")
	require.Contains(t, prompt, "- mock/mock-reasoner")

	long := strings.Repeat("a", maxJudgePromptRunes+500)
	prompt = judgeUserPrompt(SubagentTask{Prompt: long}, nil)
	require.Less(t, len(prompt), maxJudgePromptRunes+200)
}

// A coordinator with no built models cannot judge, and reports that.
func TestDefaultJudgeWithoutModels(t *testing.T) {
	t.Parallel()
	c := &coordinator{cfg: config.NewTestStore(&config.Config{})}
	s := taskSelector{cfg: c.cfg, coord: c}

	_, err := s.defaultJudge(t.Context(), SubagentTask{}, nil)
	require.ErrorContains(t, err, "no model is available to judge the selection")
}

// The default judge asks a small model over the served endpoint and takes its
// first line as the pick.
func TestDefaultJudgeAsksTheSmallModel(t *testing.T) {
	t.Parallel()

	const chunk = `{"id":"c","object":"chat.completion.chunk","created":0,"model":"mock-reasoner","choices":[{"index":0,"delta":%s,"finish_reason":%s}]}`
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprintf(w, "data: "+chunk+"\n\n", `{"role":"assistant","content":"other/other-model"}`, "null")
		fmt.Fprintf(w, "data: "+chunk+"\n\n", `{}`, `"stop"`)
		fmt.Fprint(w, "data: [DONE]\n\n")
	}))
	t.Cleanup(srv.Close)

	env := testEnv(t)
	cfgJSON := fmt.Sprintf(`{
  "options": {"disable_default_providers": true, "disable_provider_auto_update": true},
  "providers": {
    "mock": {"id": "mock", "name": "Mock", "type": "openai-compat",
      "base_url": %q, "api_key": "k",
      "models": [{"id": "mock-reasoner", "name": "R", "context_window": 8192, "default_max_tokens": 128}]},
    "other": {"id": "other", "name": "Other", "type": "openai-compat",
      "base_url": %q, "api_key": "k",
      "models": [{"id": "other-model", "name": "O", "context_window": 8192, "default_max_tokens": 128}]}
  },
  "models": {"large": {"provider": "mock", "model": "mock-reasoner"},
             "small": {"provider": "mock", "model": "mock-reasoner"}},
  "subagent_models": [{"provider": "other", "model": "other-model"}]
}`, srv.URL, srv.URL)
	require.NoError(t, os.WriteFile(filepath.Join(env.workingDir, "crush.json"), []byte(cfgJSON), 0o644))

	cfg, err := config.Init(t.Context(), env.workingDir, "", false)
	require.NoError(t, err)
	cfg.SetupAgents()

	c := &coordinator{
		cfg:         cfg,
		sessions:    env.sessions,
		messages:    env.messages,
		permissions: env.permissions,
		history:     env.history,
		filetracker: *env.filetracker,
		dispatched:  csync.NewMap[string, *dispatchedAgent](),
	}
	require.NoError(t, c.rebuildModels(t.Context()))

	s := taskSelector{cfg: cfg, coord: c}
	reply, err := s.defaultJudge(t.Context(), SubagentTask{Label: "review", Prompt: "read the diff"}, []config.SelectedModel{
		c.mainModels().Large.ModelCfg,
		{Provider: "other", Model: "other-model"},
	})
	require.NoError(t, err)
	require.Equal(t, "other/other-model", reply)

	sel, refusal, err := autoSelector{cfg: cfg, coord: c}.Select(t.Context(), SubagentTask{
		Label:  "review",
		Prompt: "read the diff and report risks",
	})
	require.NoError(t, err)
	require.Empty(t, refusal)
	require.Equal(t, config.SelectedModel{Provider: "other", Model: "other-model"}, sel)
}

// A dispatch without an override runs on the selected model, and keeps the
// shared agent when the selection lands on the configured large model.
func TestSelectDispatchAgentUsesSelection(t *testing.T) {
	t.Parallel()
	c := newSubagentTestCoordinator(t,
		config.SelectedModel{Provider: "other", Model: "other-model"},
	)
	parent := "parent-session"

	c.selector = fakeSelector{sel: config.SelectedModel{Provider: "other", Model: "other-model"}}
	agent, sel, hasOverride, refusal := c.selectDispatchAgent(t.Context(), accessRead, false, AgentDispatchParams{
		Prompt: "refactor the parser",
		Label:  "refactor",
	}, parent)
	require.Empty(t, refusal)
	require.False(t, hasOverride, "the call asked for no model")
	require.Equal(t, config.SelectedModel{Provider: "other", Model: "other-model"}, sel)
	require.NotNil(t, agent)
	require.Equal(t, "other-model", agent.Model().ModelCfg.Model)

	large := c.mainModels().Large.ModelCfg
	c.selector = fakeSelector{sel: large}
	agent, sel, _, refusal = c.selectDispatchAgent(t.Context(), accessRead, false, AgentDispatchParams{
		Prompt: "refactor the parser",
	}, parent)
	require.Empty(t, refusal)
	require.Empty(t, sel, "the shared agent carries no pinned selection")
	require.Nil(t, agent, "the shared subagent serves the large model")
}

// An explicit override is not touched by the selection.
func TestSelectDispatchAgentKeepsExplicitOverride(t *testing.T) {
	t.Parallel()
	c := newSubagentTestCoordinator(t,
		config.SelectedModel{Provider: "other", Model: "other-model"},
	)
	calls := 0
	c.selector = countingSelector{onSelect: func() { calls++ }}

	_, sel, hasOverride, refusal := c.selectDispatchAgent(t.Context(), accessRead, false, AgentDispatchParams{
		Model:    "mock-model",
		Provider: "mock",
	}, "parent-session")
	require.Empty(t, refusal)
	require.True(t, hasOverride)
	require.Equal(t, config.SelectedModel{Provider: "mock", Model: "mock-model"}, sel)
	require.Zero(t, calls)
}

// A selection refusal reaches the caller as retryable model-facing text.
func TestSelectDispatchAgentReportsSelectionRefusal(t *testing.T) {
	t.Parallel()
	c := newSubagentTestCoordinator(t)
	c.selector = fakeSelector{refusal: "pick another model"}

	agent, _, _, refusal := c.selectDispatchAgent(t.Context(), accessRead, false, AgentDispatchParams{
		Prompt: "refactor the parser",
	}, "parent-session")
	require.Nil(t, agent)
	require.Equal(t, "pick another model", refusal)
}

// countingSelector records how often the dispatch consulted the selector.
type countingSelector struct {
	onSelect func()
}

func (s countingSelector) Select(_ context.Context, _ SubagentTask) (config.SelectedModel, string, error) {
	s.onSelect()
	return config.SelectedModel{}, "", nil
}
