package rules

import (
	"errors"
	"fmt"
	"os"

	"github.com/130e/cmdcenter/internal/model"
	"gopkg.in/yaml.v3"
)

func Load(path string) (*model.Rule, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}

	var r model.Rule
	if err := yaml.Unmarshal(b, &r); err != nil {
		return nil, err
	}

	if err := validate(&r); err != nil {
		return nil, err
	}
	return &r, nil
}

func validate(r *model.Rule) error {
	if r.Name == "" {
		return errors.New("rule name required")
	}
	if len(r.Agents) == 0 {
		return errors.New("at least one agent required")
	}
	if len(r.Steps) == 0 {
		return errors.New("at least one step required")
	}
	if r.Defaults.StepTimeoutSec <= 0 {
		r.Defaults.StepTimeoutSec = 60
	}

	agentSet := map[string]struct{}{}
	tokens := map[string]struct{}{}
	for _, a := range r.Agents {
		if a.ID == "" {
			return errors.New("agent id required")
		}
		if a.Token == "" {
			return fmt.Errorf("agent %q token required", a.ID)
		}
		if _, ok := agentSet[a.ID]; ok {
			return fmt.Errorf("duplicate agent id %q", a.ID)
		}
		agentSet[a.ID] = struct{}{}
		tokens[a.Token] = struct{}{}
	}
	if len(tokens) != len(r.Agents) {
		return errors.New("agent tokens must be unique")
	}

	stepSet := map[string]struct{}{}
	initCount := 0
	for i := range r.Steps {
		s := &r.Steps[i]
		if s.ID == "" {
			return errors.New("step id required")
		}
		if _, ok := stepSet[s.ID]; ok {
			return fmt.Errorf("duplicate step id %q", s.ID)
		}
		stepSet[s.ID] = struct{}{}
		if s.Timeout <= 0 {
			s.Timeout = r.Defaults.StepTimeoutSec
		}
		if len(s.Agent) == 0 {
			return fmt.Errorf("step %q missing agent", s.ID)
		}
		if s.Action == model.ActionInit {
			initCount++
			if i != 0 {
				return fmt.Errorf("step %q: init must be first step", s.ID)
			}
			if len(s.DependsOn) > 0 {
				return fmt.Errorf("step %q: init cannot have depends_on", s.ID)
			}
			if len(s.Agent) != 1 {
				return fmt.Errorf("step %q: init must target exactly one agent", s.ID)
			}
		}
		for _, aid := range s.Agent {
			if _, ok := agentSet[aid]; !ok {
				return fmt.Errorf("step %q references unknown agent %q", s.ID, aid)
			}
		}
		if err := validateStep(s); err != nil {
			return fmt.Errorf("step %q: %w", s.ID, err)
		}
	}

	for _, s := range r.Steps {
		for _, dep := range s.DependsOn {
			if _, ok := stepSet[dep]; !ok {
				return fmt.Errorf("step %q depends on unknown step %q", s.ID, dep)
			}
		}
	}

	if hasCycle(r.Steps) {
		return errors.New("steps contain dependency cycle")
	}
	if initCount != 1 {
		return errors.New("exactly one init step is required")
	}

	return nil
}

func validateStep(s *model.RuleStep) error {
	switch s.Action {
	case model.ActionInit:
		if s.Handle != "" {
			return errors.New("init cannot have handle")
		}
		if s.For != "" {
			return errors.New("init cannot have for")
		}
		if s.Command.Program != "" || len(s.Command.Args) > 0 || len(s.Command.Env) > 0 {
			return errors.New("init cannot have command")
		}
	case model.ActionStart:
		if s.Handle == "" {
			return errors.New("start requires handle")
		}
		if s.Command.Program == "" {
			return errors.New("start requires command.program")
		}
	case model.ActionWait:
		if s.Handle == "" {
			return errors.New("wait requires handle")
		}
		switch s.For {
		case model.WaitAnyStarted, model.WaitSuccess, model.WaitFailed, model.WaitStopped, model.WaitAny:
		default:
			return fmt.Errorf("wait has unsupported for=%q", s.For)
		}
	case model.ActionStop:
		if s.Handle == "" {
			return errors.New("stop requires handle")
		}
	case model.ActionExit:
		// no-op
	default:
		return fmt.Errorf("unsupported action %q", s.Action)
	}
	return nil
}

func hasCycle(steps []model.RuleStep) bool {
	deps := map[string][]string{}
	for _, s := range steps {
		deps[s.ID] = append([]string(nil), s.DependsOn...)
	}

	state := map[string]int{}
	var dfs func(string) bool
	dfs = func(id string) bool {
		if state[id] == 1 {
			return true
		}
		if state[id] == 2 {
			return false
		}
		state[id] = 1
		for _, dep := range deps[id] {
			if dfs(dep) {
				return true
			}
		}
		state[id] = 2
		return false
	}

	for id := range deps {
		if dfs(id) {
			return true
		}
	}
	return false
}
