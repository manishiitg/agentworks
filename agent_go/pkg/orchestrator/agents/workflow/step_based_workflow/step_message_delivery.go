package step_based_workflow

import (
	"context"
	"fmt"
	"strings"

	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/orchestrator/agents"

	"github.com/manishiitg/multi-llm-provider-go/llmtypes"
)

type workshopStepMessageTarget struct {
	provider string
	phase    string
	deliver  func(context.Context, string) (string, error)
}

func (r *WorkshopStepRegistry) bindMessageTarget(executionID string, target workshopStepMessageTarget) (uint64, error) {
	r.mu.RLock()
	exec := r.executions[executionID]
	r.mu.RUnlock()
	if exec == nil {
		return 0, ErrWorkshopExecutionNotFound
	}

	exec.messageSendMu.Lock()
	defer exec.messageSendMu.Unlock()
	exec.mu.Lock()
	defer exec.mu.Unlock()
	if exec.Status != WorkshopStepRunning {
		return 0, fmt.Errorf("execution %q is not running", executionID)
	}
	exec.messageTargetGeneration++
	token := exec.messageTargetGeneration
	exec.messageTarget = &target
	return token, nil
}

func (r *WorkshopStepRegistry) clearMessageTarget(executionID string, token uint64) {
	r.mu.RLock()
	exec := r.executions[executionID]
	r.mu.RUnlock()
	if exec == nil {
		return
	}

	exec.messageSendMu.Lock()
	defer exec.messageSendMu.Unlock()
	exec.mu.Lock()
	defer exec.mu.Unlock()
	if exec.messageTargetGeneration == token {
		exec.messageTarget = nil
	}
}

func (hcpo *StepBasedWorkflowOrchestrator) withWorkshopMessageTarget(
	ctx context.Context,
	stepID string,
	phase string,
	agent agents.OrchestratorAgent,
	run func() (string, []llmtypes.MessageContent, error),
) (string, []llmtypes.MessageContent, error) {
	if run == nil {
		return "", nil, fmt.Errorf("agent execution callback is required")
	}
	executionID := currentWorkshopParentExecutionID(ctx)
	if executionID == "" || hcpo.workshopStepRegistry == nil || agent == nil {
		return run()
	}
	baseAgent := agent.GetBaseAgent()
	if baseAgent == nil || baseAgent.Agent() == nil || agent.GetConfig() == nil {
		return run()
	}
	provider := strings.TrimSpace(agent.GetConfig().LLMConfig.Primary.Provider)
	target := workshopStepMessageTarget{
		provider: provider,
		phase:    strings.TrimSpace(phase),
		deliver: func(deliveryCtx context.Context, message string) (string, error) {
			delivery, err := baseAgent.Send(deliveryCtx, message)
			return string(delivery.Status), err
		},
	}
	token, err := hcpo.workshopStepRegistry.bindMessageTarget(executionID, target)
	if err != nil {
		return run()
	}
	defer hcpo.workshopStepRegistry.clearMessageTarget(executionID, token)
	return run()
}
