package model

import "time"

const (
	ActionInit  = "init"
	ActionStart = "start"
	ActionWait  = "wait"
	ActionStop  = "stop"
	ActionExit  = "exit"
)

const (
	WaitAnyStarted = "any_started"
	WaitSuccess    = "success"
	WaitFailed     = "failed"
	WaitStopped    = "stopped"
	WaitAny        = "any"
)

type Rule struct {
	Name     string      `yaml:"name"`
	Defaults RuleDefault `yaml:"defaults"`
	Agents   []RuleAgent `yaml:"agents"`
	Steps    []RuleStep  `yaml:"steps"`
}

type RuleDefault struct {
	StepTimeoutSec int `yaml:"step_timeout_sec"`
}

type RuleAgent struct {
	ID    string `yaml:"id"`
	Token string `yaml:"token"`
}

type RuleStep struct {
	ID        string        `yaml:"id"`
	Action    string        `yaml:"action"`
	Agent     AgentSelector `yaml:"agent"`
	Handle    string        `yaml:"handle"`
	For       string        `yaml:"for"`
	Command   StepCommand   `yaml:"command"`
	DependsOn []string      `yaml:"depends_on"`
	Timeout   int           `yaml:"timeout_sec"`
}

type StepCommand struct {
	Program string            `yaml:"program"`
	Args    []string          `yaml:"args"`
	Env     map[string]string `yaml:"env"`
}

type AgentSelector []string

func (a *AgentSelector) UnmarshalYAML(unmarshal func(interface{}) error) error {
	var single string
	if err := unmarshal(&single); err == nil {
		if single == "" {
			*a = nil
			return nil
		}
		*a = []string{single}
		return nil
	}
	var many []string
	if err := unmarshal(&many); err == nil {
		*a = many
		return nil
	}
	return nil
}

type Command struct {
	Type         string            `json:"type"`
	RunName      string            `json:"run_name"`
	SessionState string            `json:"session_state,omitempty"`
	StepID       string            `json:"step_id"`
	Action       string            `json:"action"`
	Handle       string            `json:"handle,omitempty"`
	Program      string            `json:"program,omitempty"`
	Args         []string          `json:"args,omitempty"`
	Env          map[string]string `json:"env,omitempty"`
	TimeoutSec   int               `json:"timeout_sec,omitempty"`
}

type AgentRegister struct {
	AgentID string `json:"agent_id"`
	Token   string `json:"token"`
	RunName string `json:"run_name"`
}

type AgentPoll struct {
	AgentID string `json:"agent_id"`
	Token   string `json:"token"`
	RunName string `json:"run_name"`
}

type Event struct {
	AgentID  string            `json:"agent_id"`
	Token    string            `json:"token,omitempty"`
	RunName  string            `json:"run_name"`
	StepID   string            `json:"step_id,omitempty"`
	Handle   string            `json:"handle,omitempty"`
	Kind     string            `json:"kind"`
	Status   string            `json:"status,omitempty"`
	Message  string            `json:"message,omitempty"`
	Vars     map[string]string `json:"vars,omitempty"`
	ExitCode int               `json:"exit_code,omitempty"`
	At       time.Time         `json:"at"`
}
