package agent

import (
	"context"
	_ "embed"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"charm.land/fantasy"

	"github.com/charmbracelet/crush/internal/config"
)

//go:embed templates/subagent_model_select.md
var subagentModelSelectPrompt []byte

// subagentSelectTimeout bounds the one-shot judge call. A hung judge must
// not block the dispatch; the fallback candidate serves instead.
const subagentSelectTimeout = 30 * time.Second

// maxJudgePromptRunes keeps a huge dispatch prompt from crowding the judge
// call; the label and the model list still reach it.
const maxJudgePromptRunes = 2000

// SubagentTask describes the dispatch whose model still needs choosing.
type SubagentTask struct {
	Prompt string
	Label  string
	Access string
	// ReadOnly marks the read-only variant of the parent session.
	ReadOnly bool
	// Parent is the parent session's pinned selection.
	Parent config.SelectedModel
}

// SubagentSelector picks the model a dispatch runs on. A non-empty refusal
// is model-facing text so the call can be retried, matching the contract
// resolveModelOverride keeps for requested overrides.
type SubagentSelector interface {
	Select(ctx context.Context, task SubagentTask) (config.SelectedModel, string, error)
}

// SubagentCandidates lists the models a dispatch may run on: the parent
// session's pinned selection first (falling back to the configured large
// model when the parent pins none), then every configured subagent entry
// in order, deduplicated.
func SubagentCandidates(cfg *config.Config, parent config.SelectedModel) []config.SelectedModel {
	var candidates []config.SelectedModel
	seen := make(map[string]bool)
	appendUnique := func(sel config.SelectedModel) {
		if sel.Provider == "" || sel.Model == "" {
			return
		}
		key := sel.Provider + "/" + sel.Model
		if seen[key] {
			return
		}
		seen[key] = true
		candidates = append(candidates, sel)
	}
	if parent.Provider != "" && parent.Model != "" {
		appendUnique(parent)
	} else {
		appendUnique(cfg.Models[config.SelectedModelTypeLarge])
	}
	for _, sel := range cfg.SubagentSelections() {
		appendUnique(sel)
	}
	return candidates
}

// firstSelector is the default: it picks the first candidate, which is the
// parent session's pinned model or the configured large model. It preserves
// today's behavior when no selection rules are configured.
type firstSelector struct {
	cfg *config.ConfigStore
}

func (s firstSelector) Select(_ context.Context, task SubagentTask) (config.SelectedModel, string, error) {
	candidates := SubagentCandidates(s.cfg.Config(), task.Parent)
	if len(candidates) == 0 {
		return config.SelectedModel{}, "no subagent model is configured", nil
	}
	return candidates[0], "", nil
}

// autoSelector reads the configured subagent list per call, so a mid-session
// config reload is honored: with no entries it behaves like firstSelector
// (today's behavior), and with entries it asks a small model to judge.
type autoSelector struct {
	cfg   *config.ConfigStore
	coord *coordinator
}

func (s autoSelector) Select(ctx context.Context, task SubagentTask) (config.SelectedModel, string, error) {
	if len(s.cfg.Config().SubagentSelections()) == 0 {
		return firstSelector{cfg: s.cfg}.Select(ctx, task)
	}
	return taskSelector{cfg: s.cfg, coord: s.coord}.Select(ctx, task)
}

// taskSelector judges among the candidates with a one-shot call on the
// configured small model. judge performs the pick and returns the raw
// reply; it defaults to defaultJudge and exists as a seam for tests.
type taskSelector struct {
	cfg   *config.ConfigStore
	coord *coordinator
	judge func(ctx context.Context, task SubagentTask, candidates []config.SelectedModel) (string, error)
}

func (s taskSelector) Select(ctx context.Context, task SubagentTask) (config.SelectedModel, string, error) {
	candidates := SubagentCandidates(s.cfg.Config(), task.Parent)
	if len(candidates) == 0 {
		return config.SelectedModel{}, "no subagent model is configured", nil
	}
	// The judge only sees models the catalog can serve right now.
	var servable []config.SelectedModel
	for _, sel := range candidates {
		if _, refusal := s.coord.availableModel(sel); refusal == "" {
			servable = append(servable, sel)
		}
	}
	if len(servable) == 0 {
		// Nothing is servable; let the caller's validation report it.
		return candidates[0], "", nil
	}
	if len(servable) == 1 {
		return servable[0], "", nil
	}

	ask := s.judge
	if ask == nil {
		ask = s.defaultJudge
	}
	reply, err := ask(ctx, task, servable)
	if err != nil {
		slog.Warn("Subagent model selection failed; using the first candidate", "error", err)
		return servable[0], "", nil
	}
	sel, ok := matchJudgeReply(reply, servable)
	if !ok {
		slog.Warn("Subagent model selection named an unknown model; using the first candidate", "reply", strings.TrimSpace(reply))
		return servable[0], "", nil
	}
	return sel, "", nil
}

// defaultJudge runs the one-shot pick on the configured small model,
// falling back to the large model when no small model is configured.
func (s taskSelector) defaultJudge(ctx context.Context, task SubagentTask, candidates []config.SelectedModel) (string, error) {
	judge := s.coord.subAgentModels().Small
	if judge.Model == nil {
		judge = s.coord.subAgentModels().Large
	}
	if judge.Model == nil {
		return "", errors.New("no model is available to judge the selection")
	}

	ctx, cancel := context.WithTimeout(ctx, subagentSelectTimeout)
	defer cancel()

	tokens := int64(64)
	if judge.CatwalkCfg.CanReason() {
		tokens = judge.CatwalkCfg.DefaultMaxTokens
	}
	agent := fantasy.NewAgent(
		judge.Model,
		fantasy.WithSystemPrompt(string(subagentModelSelectPrompt)+"\n /no_think"),
		fantasy.WithMaxOutputTokens(tokens),
		fantasy.WithUserAgent(userAgent),
	)
	result, err := agent.Stream(ctx, fantasy.AgentStreamCall{Prompt: judgeUserPrompt(task, candidates)})
	if err != nil {
		return "", err
	}
	return result.Response.Content.Text(), nil
}

// judgeUserPrompt describes the task and lists the models the judge may
// pick from.
func judgeUserPrompt(task SubagentTask, candidates []config.SelectedModel) string {
	var b strings.Builder
	b.WriteString("Task for the subagent:\n")
	if task.Label != "" {
		fmt.Fprintf(&b, "Label: %s\n", task.Label)
	}
	prompt := strings.TrimSpace(task.Prompt)
	if runes := []rune(prompt); len(runes) > maxJudgePromptRunes {
		prompt = string(runes[:maxJudgePromptRunes])
	}
	b.WriteString(prompt)
	if task.ReadOnly {
		b.WriteString("\nThe subagent is read-only.")
	}
	b.WriteString("\n\nModels it may run on:\n")
	for _, cand := range candidates {
		fmt.Fprintf(&b, "- %s/%s\n", cand.Provider, cand.Model)
	}
	return b.String()
}

// matchJudgeReply resolves the judge's reply to a candidate, accepting a
// bare model id or provider/model, case-insensitively. It reports false
// when the reply names no candidate, so the caller can fall back.
func matchJudgeReply(reply string, candidates []config.SelectedModel) (config.SelectedModel, bool) {
	line := ""
	for l := range strings.SplitSeq(reply, "\n") {
		trimmed := strings.Trim(strings.TrimSpace(l), "`\"'")
		if trimmed != "" {
			line = trimmed
			break
		}
	}
	if line == "" {
		return config.SelectedModel{}, false
	}
	lower := strings.ToLower(line)
	for _, cand := range candidates {
		if strings.ToLower(cand.Provider+"/"+cand.Model) == lower {
			return cand, true
		}
	}
	for _, cand := range candidates {
		if strings.ToLower(cand.Model) == lower {
			return cand, true
		}
	}
	return config.SelectedModel{}, false
}

// selectSubagentModel resolves the no-override dispatch model through the
// configured selector, validating the result against the provider catalog.
func (c *coordinator) selectSubagentModel(ctx context.Context, task SubagentTask) (config.SelectedModel, string) {
	sel := c.selector
	if sel == nil {
		sel = firstSelector{cfg: c.cfg}
	}
	selection, refusal, err := sel.Select(ctx, task)
	if err != nil {
		return config.SelectedModel{}, "failed to select a subagent model: " + err.Error()
	}
	if refusal != "" {
		return config.SelectedModel{}, refusal
	}
	if _, refusal := c.availableModel(selection); refusal != "" {
		return config.SelectedModel{}, refusal
	}
	return selection, ""
}
