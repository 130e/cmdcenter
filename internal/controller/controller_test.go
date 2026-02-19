package controller

import (
	"testing"

	"github.com/130e/cmdcenter/internal/model"
)

func TestApplyStepFinishedIgnoresNonOwnerAgent(t *testing.T) {
	s := New(&model.Rule{
		Name: "demo",
		Agents: []model.RuleAgent{
			{ID: "a", Token: "ta"},
			{ID: "b", Token: "tb"},
		},
		Steps: []model.RuleStep{
			{ID: "init", Action: model.ActionInit, Agent: []string{"a"}},
			{
				ID:     "s1",
				Action: model.ActionStart,
				Agent:  []string{"a"},
				Command: model.StepCommand{
					Program: "echo",
				},
				Timeout: 10,
			},
		},
	})
	sess := &Session{
		Steps: map[string]*StepRuntime{
			"s1": {Status: StepRunning, PendingAcks: 1, ackedAgents: map[string]struct{}{}},
		},
	}

	s.applyEventLocked(sess, model.Event{
		Kind:    "step_finished",
		StepID:  "s1",
		AgentID: "b",
		Status:  StepSuccess,
	})

	rt := sess.Steps["s1"]
	if rt.PendingAcks != 1 {
		t.Fatalf("expected pending_acks to remain 1, got %d", rt.PendingAcks)
	}
	if rt.Status != StepRunning {
		t.Fatalf("expected status %q, got %q", StepRunning, rt.Status)
	}
	if len(rt.ackedAgents) != 0 {
		t.Fatalf("expected no acked agents, got %d", len(rt.ackedAgents))
	}
}

func TestApplyStepFinishedDedupesPerAgent(t *testing.T) {
	s := New(&model.Rule{
		Name: "demo",
		Agents: []model.RuleAgent{
			{ID: "a", Token: "ta"},
			{ID: "b", Token: "tb"},
		},
		Steps: []model.RuleStep{
			{ID: "init", Action: model.ActionInit, Agent: []string{"a"}},
			{
				ID:     "s1",
				Action: model.ActionStart,
				Agent:  []string{"a", "b"},
				Command: model.StepCommand{
					Program: "echo",
				},
				Timeout: 10,
			},
		},
	})
	sess := &Session{
		Steps: map[string]*StepRuntime{
			"s1": {Status: StepRunning, PendingAcks: 2, ackedAgents: map[string]struct{}{}},
		},
	}

	s.applyEventLocked(sess, model.Event{
		Kind:    "step_finished",
		StepID:  "s1",
		AgentID: "a",
		Status:  StepSuccess,
	})
	s.applyEventLocked(sess, model.Event{
		Kind:    "step_finished",
		StepID:  "s1",
		AgentID: "a",
		Status:  StepFailed,
		Message: "duplicate should be ignored",
	})

	rt := sess.Steps["s1"]
	if rt.PendingAcks != 1 {
		t.Fatalf("expected pending_acks to be 1 after duplicate ack, got %d", rt.PendingAcks)
	}
	if rt.FailedAcks != 0 {
		t.Fatalf("expected failed_acks to remain 0 after duplicate ack, got %d", rt.FailedAcks)
	}
	if rt.Status != StepRunning {
		t.Fatalf("expected status %q after duplicate ack, got %q", StepRunning, rt.Status)
	}

	s.applyEventLocked(sess, model.Event{
		Kind:    "step_finished",
		StepID:  "s1",
		AgentID: "b",
		Status:  StepSuccess,
	})
	if rt.PendingAcks != 0 {
		t.Fatalf("expected pending_acks 0 after second unique ack, got %d", rt.PendingAcks)
	}
	if rt.Status != StepSuccess {
		t.Fatalf("expected status %q after all unique acks, got %q", StepSuccess, rt.Status)
	}
}

func TestApplyStepFinishedNonOwnerCannotFailStep(t *testing.T) {
	s := New(&model.Rule{
		Name: "demo",
		Agents: []model.RuleAgent{
			{ID: "a", Token: "ta"},
			{ID: "b", Token: "tb"},
		},
		Steps: []model.RuleStep{
			{ID: "init", Action: model.ActionInit, Agent: []string{"a"}},
			{
				ID:      "s1",
				Action:  model.ActionStop,
				Agent:   []string{"a"},
				Handle:  "h1",
				Timeout: 10,
			},
		},
	})
	sess := &Session{
		Steps: map[string]*StepRuntime{
			"s1": {Status: StepRunning, PendingAcks: 1, ackedAgents: map[string]struct{}{}},
		},
	}

	s.applyEventLocked(sess, model.Event{
		Kind:    "step_finished",
		StepID:  "s1",
		AgentID: "b",
		Status:  StepFailed,
		Message: "unauthorized failure",
	})

	rt := sess.Steps["s1"]
	if rt.FailedAcks != 0 {
		t.Fatalf("expected failed_acks to remain 0, got %d", rt.FailedAcks)
	}
	if rt.Message != "" {
		t.Fatalf("expected message unchanged, got %q", rt.Message)
	}
	if rt.Status != StepRunning {
		t.Fatalf("expected status %q, got %q", StepRunning, rt.Status)
	}
}

func TestHandleUpdatePersistsZeroExitCodeOnTerminal(t *testing.T) {
	s := New(&model.Rule{Name: "demo"})
	sess := &Session{
		Handles: map[string]map[string]*HandleRuntime{},
		Vars:    map[string]string{},
	}

	s.applyEventLocked(sess, model.Event{
		Kind:     "handle_update",
		AgentID:  "a",
		Handle:   "h1",
		Status:   HandleFailed,
		ExitCode: 9,
	})

	h := sess.Handles["a"]["h1"]
	if h.ExitCode != 9 {
		t.Fatalf("expected exit code 9 after failure update, got %d", h.ExitCode)
	}

	s.applyEventLocked(sess, model.Event{
		Kind:     "handle_update",
		AgentID:  "a",
		Handle:   "h1",
		Status:   HandleSuccess,
		ExitCode: 0,
	})

	if h.ExitCode != 0 {
		t.Fatalf("expected exit code reset to 0 on terminal success update, got %d", h.ExitCode)
	}
	if h.Status != HandleSuccess {
		t.Fatalf("expected status %q, got %q", HandleSuccess, h.Status)
	}
}
