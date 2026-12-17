package agent

import (
	"encoding/json"
	"sort"
	"testing"

	"github.com/ridhomujizat/lana-harness/core"
	"github.com/ridhomujizat/lana-harness/internal/agenthome"
	"github.com/ridhomujizat/lana-harness/tools"
)

func allStandardToolsRegistry(t *testing.T) *tools.Registry {
	t.Helper()
	reg := tools.NewRegistry()
	guard := &tools.Guard{}
	for _, tool := range []core.Tool{
		tools.NewReadFile(guard),
		tools.NewWriteFile(guard),
		tools.NewEditFile(guard),
		tools.NewSendFile(guard),
		tools.NewGlob(guard),
		tools.NewGrep(guard),
		tools.NewBash(guard),
		tools.NewJobOutput(),
		tools.NewJobList(),
		tools.NewJobKill(),
		tools.NewWebFetch(guard),
		tools.NewWebSearch(),
		tools.NewMemoryRead(),
		tools.NewMemoryWrite(),
		tools.NewSessionSearch(),
		tools.NewKnowledgeSearch(),
		tools.NewKnowledgeRead(),
		tools.NewKnowledgeWrite(),
		tools.NewKnowledgeIngest(),
		tools.NewSkillWrite(),
		tools.NewToolSearch(),
		tools.NewMCPManage(),
		tools.NewAskUser(),
		tools.NewSecretRequest(),
		tools.NewCalendar(nil),
		tools.NewWorkflow(nil),
		tools.NewUsageStats(nil),
	} {
		if err := reg.Register(tool); err != nil {
			t.Fatal(err)
		}
	}
	return reg
}

func measureToolPayloadBytes(t *testing.T, reg *tools.Registry, names []string) (specBytes, guidanceBytes int) {
	t.Helper()
	specs, err := reg.Specs(names)
	if err != nil {
		t.Fatal(err)
	}
	raw, err := json.Marshal(specs)
	if err != nil {
		t.Fatal(err)
	}
	specBytes = len(raw)
	for _, name := range names {
		tool, ok := reg.Get(name)
		if !ok {
			continue
		}
		if g, ok := tool.(core.ToolGuidance); ok {
			guidanceBytes += len(g.PromptGuidance())
		}
	}
	return specBytes, guidanceBytes
}

// TestFirstTurnTokenReductionBenchmark verifies that default built-in deferral
// cuts tool declaration + guidance bytes by well over the 40-60% target and
// reduces estimated first-turn ("halo") input tokens by > 50%.
func TestFirstTurnTokenReductionBenchmark(t *testing.T) {
	reg := allStandardToolsRegistry(t)
	offered := append(append([]string(nil), core.StandardTools...), "mcp_manage", "job_kill", "job_list", "job_output")
	sort.Strings(offered)

	// Baseline: defer_tools = false (all 26 default tools eagerly loaded).
	off := false
	baseAll, defAll := planDeferral(offered, &off, alwaysDeferrable, true)
	if len(baseAll) != 26 || len(defAll) != 0 {
		t.Fatalf("baseline tools=%d deferred=%d", len(baseAll), len(defAll))
	}
	beforeSpec, beforeGuidance := measureToolPayloadBytes(t, reg, baseAll)
	beforeTotal := beforeSpec + beforeGuidance

	// Optimized default: defer_tools = nil (smart built-in deferral active).
	baseOpt, defOpt := planDeferral(offered, nil, alwaysDeferrable, true)
	afterSpec, afterGuidance := measureToolPayloadBytes(t, reg, baseOpt)
	deferredIndexText := agenthome.Build(agenthome.PromptInput{
		Agent:         "assistant",
		DeferredTools: defOpt,
	})
	baseOnlyText := agenthome.Build(agenthome.PromptInput{
		Agent: "assistant",
	})
	deferredIndexOverhead := len(deferredIndexText) - len(baseOnlyText)
	afterTotal := afterSpec + afterGuidance + deferredIndexOverhead

	reductionPct := float64(beforeTotal-afterTotal) * 100.0 / float64(beforeTotal)
	t.Logf("Tool payload bytes: before=%d (%d tools) -> after=%d (%d active + %d deferred, index=%d B) | reduction=%.1f%%",
		beforeTotal, len(baseAll), afterTotal, len(baseOpt), len(defOpt), deferredIndexOverhead, reductionPct)
	if reductionPct < 50.0 {
		t.Fatalf("tool payload reduction = %.1f%%, want >= 50%%", reductionPct)
	}

	// Estimate first-turn input tokens for a simple "halo" message.
	persona := "You are Lana, a helpful personal AI assistant."
	beforePrompt := agenthome.Build(agenthome.PromptInput{Agent: "assistant", Persona: persona})
	afterPrompt := agenthome.Build(agenthome.PromptInput{Agent: "assistant", Persona: persona, DeferredTools: defOpt})
	beforeFirstTurnTokens := (len(beforePrompt) + beforeSpec + beforeGuidance + len("halo")) / 4
	afterFirstTurnTokens := (len(afterPrompt) + afterSpec + afterGuidance + len("halo")) / 4
	firstTurnReduction := float64(beforeFirstTurnTokens-afterFirstTurnTokens) * 100.0 / float64(beforeFirstTurnTokens)
	t.Logf("First-turn 'halo' estimated tokens: before=%d -> after=%d | reduction=%.1f%%",
		beforeFirstTurnTokens, afterFirstTurnTokens, firstTurnReduction)
	if firstTurnReduction < 50.0 {
		t.Fatalf("first-turn token reduction = %.1f%%, want >= 50%%", firstTurnReduction)
	}
}
