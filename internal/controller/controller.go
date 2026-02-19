package controller

import (
	"encoding/json"
	"fmt"
	"log"
	"net/http"
	"regexp"
	"sync"
	"time"

	"github.com/130e/cmdcenter/internal/model"
)

const (
	StepPending = "pending"
	StepRunning = "running"
	StepSuccess = "success"
	StepFailed  = "failed"
)

const (
	HandleRunning = "running"
	HandleSuccess = "success"
	HandleFailed  = "failed"
	HandleStopped = "stopped"
)

var varPattern = regexp.MustCompile(`\$\{([a-zA-Z0-9_\-]+)\}`)

type StepRuntime struct {
	Status      string    `json:"status"`
	Message     string    `json:"message,omitempty"`
	PendingAcks int       `json:"pending_acks,omitempty"`
	FailedAcks  int       `json:"failed_acks,omitempty"`
	StartedAt   time.Time `json:"started_at,omitempty"`
	ackedAgents map[string]struct{}
}

type HandleRuntime struct {
	Status    string    `json:"status,omitempty"`
	Message   string    `json:"message,omitempty"`
	ExitCode  int       `json:"exit_code,omitempty"`
	StartedAt time.Time `json:"started_at,omitempty"`
	EndedAt   time.Time `json:"ended_at,omitempty"`
	UpdatedAt time.Time `json:"updated_at"`
}

type Session struct {
	ID        string                               `json:"id"`
	RunName   string                               `json:"run_name"`
	CreatedAt time.Time                            `json:"created_at"`
	EndedAt   time.Time                            `json:"ended_at,omitempty"`
	State     string                               `json:"state"`
	Vars      map[string]string                    `json:"vars"`
	Steps     map[string]*StepRuntime              `json:"steps"`
	Handles   map[string]map[string]*HandleRuntime `json:"handles"`
	Events    []model.Event                        `json:"events"`
	StepOrder []string                             `json:"step_order"`
}

type Server struct {
	mu        sync.Mutex
	rule      *model.Rule
	stepsByID map[string]model.RuleStep
	tokens    map[string]string
	online    map[string]bool
	queues    map[string][]model.Command
	initStep  model.RuleStep

	active *Session
	last   *Session
	nextID int
}

func New(rule *model.Rule) *Server {
	tokens := map[string]string{}
	stepsByID := map[string]model.RuleStep{}
	var initStep model.RuleStep
	for _, a := range rule.Agents {
		tokens[a.ID] = a.Token
	}
	for _, step := range rule.Steps {
		stepsByID[step.ID] = step
		if step.Action == model.ActionInit && initStep.ID == "" {
			initStep = step
		}
	}
	return &Server{
		rule:      rule,
		stepsByID: stepsByID,
		tokens:    tokens,
		online:    map[string]bool{},
		queues:    map[string][]model.Command{},
		initStep:  initStep,
		nextID:    1,
	}
}

func (s *Server) Routes(mux *http.ServeMux) {
	mux.HandleFunc("/register", s.handleRegister)
	mux.HandleFunc("/poll", s.handlePoll)
	mux.HandleFunc("/event", s.handleEvent)
	mux.HandleFunc("/session", s.handleSession)
}

func (s *Server) handleRegister(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	var req model.AgentRegister
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	if !s.validAgent(req.AgentID, req.Token) {
		http.Error(w, "invalid token", http.StatusForbidden)
		return
	}
	if req.RunName != s.rule.Name {
		http.Error(w, "invalid run name", http.StatusForbidden)
		return
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	if s.active != nil {
		http.Error(w, "session already active", http.StatusConflict)
		return
	}

	s.online[req.AgentID] = true
	respondJSON(w, map[string]string{"status": "ok"})
}

func (s *Server) handlePoll(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	var req model.AgentPoll
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	if !s.validAgent(req.AgentID, req.Token) {
		http.Error(w, "invalid token", http.StatusForbidden)
		return
	}
	if req.RunName != s.rule.Name {
		http.Error(w, "invalid run name", http.StatusForbidden)
		return
	}

	deadline := time.Now().Add(15 * time.Second)
	for {
		s.mu.Lock()
		if !s.online[req.AgentID] {
			s.mu.Unlock()
			http.Error(w, "agent not registered", http.StatusForbidden)
			return
		}
		s.scheduleLocked()
		if cmd, ok := s.popNextCommandLocked(req.AgentID); ok {
			cmd.SessionState = s.lifecycleStateLocked()
			s.mu.Unlock()
			respondJSON(w, cmd)
			return
		}
		s.mu.Unlock()

		if time.Now().After(deadline) {
			s.mu.Lock()
			state := s.lifecycleStateLocked()
			s.mu.Unlock()
			respondJSON(w, model.Command{Type: "noop", SessionState: state})
			return
		}
		time.Sleep(300 * time.Millisecond)
	}
}

func (s *Server) handleEvent(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	var ev model.Event
	if err := json.NewDecoder(r.Body).Decode(&ev); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	if !s.validAgent(ev.AgentID, ev.Token) {
		http.Error(w, "invalid token", http.StatusForbidden)
		return
	}
	if ev.RunName != s.rule.Name {
		http.Error(w, "invalid run name", http.StatusForbidden)
		return
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	if ev.Kind != "agent_exit" && !s.online[ev.AgentID] {
		http.Error(w, "agent not registered", http.StatusForbidden)
		return
	}

	ev.At = time.Now()
	if ev.Kind == "init" {
		if s.active != nil {
			http.Error(w, "session already active", http.StatusConflict)
			return
		}
		if ev.AgentID != s.initStep.Agent[0] {
			http.Error(w, "init sender does not match init step agent", http.StatusBadRequest)
			return
		}
		missing := s.missingRequiredAgentsLocked()
		if len(missing) > 0 {
			respondStatusJSON(w, http.StatusConflict, map[string]any{
				"status":         "not_ready",
				"message":        "required agents offline",
				"missing_agents": missing,
			})
			return
		}
		s.active = s.newSessionLocked()
		s.recordLocked(s.active, ev)
		initRT := s.active.Steps[s.initStep.ID]
		initRT.Status = StepSuccess
		initRT.Message = "init event accepted"
		initRT.StartedAt = ev.At
		for k, v := range ev.Vars {
			s.active.Vars[k] = v
		}
		s.scheduleLocked()
		respondJSON(w, map[string]string{"status": "ok"})
		return
	}

	if ev.Kind == "agent_exit" {
		s.online[ev.AgentID] = false
		if s.active == nil {
			respondJSON(w, map[string]string{"status": "ok"})
			return
		}
		s.recordLocked(s.active, ev)
		s.applyEventLocked(s.active, ev)
		s.scheduleLocked()
		respondJSON(w, map[string]string{"status": "ok"})
		return
	}

	if s.active == nil {
		http.Error(w, "no active session", http.StatusConflict)
		return
	}

	s.recordLocked(s.active, ev)
	s.applyEventLocked(s.active, ev)
	s.scheduleLocked()
	respondJSON(w, map[string]string{"status": "ok"})
}

func (s *Server) handleSession(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.active != nil {
		respondJSON(w, s.active)
		return
	}
	if s.last != nil {
		respondJSON(w, s.last)
		return
	}
	respondJSON(w, map[string]any{"state": "idle"})
}

func (s *Server) validAgent(agentID, token string) bool {
	expected, ok := s.tokens[agentID]
	return ok && expected == token
}

func (s *Server) newSessionLocked() *Session {
	steps := map[string]*StepRuntime{}
	stepOrder := make([]string, 0, len(s.rule.Steps))
	for _, st := range s.rule.Steps {
		steps[st.ID] = &StepRuntime{Status: StepPending}
		stepOrder = append(stepOrder, st.ID)
	}
	id := fmt.Sprintf("%s-%d", s.rule.Name, s.nextID)
	s.nextID++
	return &Session{
		ID:        id,
		RunName:   s.rule.Name,
		CreatedAt: time.Now(),
		State:     "active",
		Vars:      map[string]string{},
		Steps:     steps,
		Handles:   map[string]map[string]*HandleRuntime{},
		Events:    []model.Event{},
		StepOrder: stepOrder,
	}
}

func (s *Server) scheduleLocked() {
	if s.active == nil {
		return
	}
	sess := s.active
	progress := true
	for progress {
		progress = false
		for _, step := range s.rule.Steps {
			rt := sess.Steps[step.ID]
			switch rt.Status {
			case StepPending:
				if !s.depsSatisfied(sess, step.DependsOn) {
					if s.hasFailedDep(sess, step.DependsOn) {
						rt.Status = StepFailed
						rt.Message = "dependency failed"
						progress = true
					}
					continue
				}

				if step.Action == model.ActionInit {
					continue
				}
				if step.Action == model.ActionWait {
					rt.Status = StepRunning
					rt.StartedAt = time.Now()
					progress = true
					continue
				}
				if !s.agentsOnline(step.Agent) {
					continue
				}
				cmds, err := s.buildCommands(sess, step)
				if err != nil {
					rt.Status = StepFailed
					rt.Message = err.Error()
					progress = true
					continue
				}
				for agentID, cmd := range cmds {
					s.queues[agentID] = append(s.queues[agentID], cmd)
				}
				rt.Status = StepRunning
				rt.StartedAt = time.Now()
				rt.PendingAcks = len(cmds)
				rt.FailedAcks = 0
				rt.ackedAgents = map[string]struct{}{}
				s.recordLocked(sess, model.Event{RunName: sess.RunName, StepID: step.ID, Kind: "step_dispatched"})
				progress = true

			case StepRunning:
				if step.Action == model.ActionWait {
					if s.waitSatisfied(sess, step) {
						rt.Status = StepSuccess
						rt.Message = "wait condition matched"
						progress = true
						continue
					}
				}
				if rt.StartedAt.IsZero() {
					rt.StartedAt = time.Now()
				}
				if time.Since(rt.StartedAt) > time.Duration(step.Timeout)*time.Second {
					rt.Status = StepFailed
					rt.Message = "timeout"
					progress = true
				}
			}
		}
	}

	if s.isTerminalLocked(sess) {
		sess.State = "terminal"
		sess.EndedAt = time.Now()
		s.last = sess
		s.active = nil
		for k := range s.queues {
			s.queues[k] = nil
		}
	}
}

func (s *Server) applyEventLocked(sess *Session, ev model.Event) {
	switch ev.Kind {
	case "agent_exit":
		s.online[ev.AgentID] = false
		for _, step := range s.rule.Steps {
			if !stepTargetsAgent(step, ev.AgentID) {
				continue
			}
			rt, ok := sess.Steps[step.ID]
			if !ok {
				continue
			}
			if rt.Status == StepPending || rt.Status == StepRunning {
				rt.Status = StepFailed
				if ev.Message != "" {
					rt.Message = ev.Message
				} else {
					rt.Message = "agent offline: " + ev.AgentID
				}
			}
		}
	case "step_finished":
		rt, ok := sess.Steps[ev.StepID]
		if !ok || rt.Status != StepRunning {
			return
		}
		step, ok := s.stepsByID[ev.StepID]
		if !ok || !stepTargetsAgent(step, ev.AgentID) {
			return
		}
		if rt.ackedAgents == nil {
			rt.ackedAgents = map[string]struct{}{}
		}
		if _, dup := rt.ackedAgents[ev.AgentID]; dup {
			return
		}
		rt.ackedAgents[ev.AgentID] = struct{}{}
		rt.PendingAcks--
		if ev.Status != StepSuccess {
			rt.FailedAcks++
			rt.Message = ev.Message
		}
		if rt.PendingAcks <= 0 {
			if rt.FailedAcks > 0 {
				rt.Status = StepFailed
			} else {
				rt.Status = StepSuccess
			}
		}
	case "handle_update", "signal":
		if ev.Handle == "" {
			return
		}
		h := s.ensureHandleLocked(sess, ev.AgentID, ev.Handle)
		h.UpdatedAt = time.Now()
		if ev.Status != "" {
			h.Status = ev.Status
		}
		if ev.Message != "" {
			h.Message = ev.Message
		}
		if ev.ExitCode != 0 || isTerminalHandleStatus(ev.Status) {
			h.ExitCode = ev.ExitCode
		}
		if ev.Status == HandleRunning && h.StartedAt.IsZero() {
			h.StartedAt = time.Now()
		}
		if isTerminalHandleStatus(ev.Status) {
			h.EndedAt = time.Now()
		}
		for k, v := range ev.Vars {
			sess.Vars[k] = v
		}
	}
}

func stepTargetsAgent(step model.RuleStep, agentID string) bool {
	for _, aid := range step.Agent {
		if aid == agentID {
			return true
		}
	}
	return false
}

func (s *Server) ensureHandleLocked(sess *Session, agentID, handle string) *HandleRuntime {
	amap, ok := sess.Handles[agentID]
	if !ok {
		amap = map[string]*HandleRuntime{}
		sess.Handles[agentID] = amap
	}
	h, ok := amap[handle]
	if !ok {
		h = &HandleRuntime{}
		amap[handle] = h
	}
	return h
}

func (s *Server) waitSatisfied(sess *Session, step model.RuleStep) bool {
	for _, aid := range step.Agent {
		amap, ok := sess.Handles[aid]
		if !ok {
			return false
		}
		h, ok := amap[step.Handle]
		if !ok {
			return false
		}
		switch step.For {
		case model.WaitAnyStarted:
			if h.Status == "" {
				return false
			}
		case model.WaitSuccess:
			if h.Status != HandleSuccess {
				return false
			}
		case model.WaitFailed:
			if h.Status != HandleFailed {
				return false
			}
		case model.WaitStopped:
			if h.Status != HandleStopped {
				return false
			}
		case model.WaitAny:
			if !isTerminalHandleStatus(h.Status) {
				return false
			}
		default:
			return false
		}
	}
	return true
}

func isTerminalHandleStatus(status string) bool {
	return status == HandleSuccess || status == HandleFailed || status == HandleStopped
}

func (s *Server) buildCommands(sess *Session, step model.RuleStep) (map[string]model.Command, error) {
	cmds := map[string]model.Command{}
	for _, aid := range step.Agent {
		cmd := model.Command{
			Type:       "command",
			RunName:    sess.RunName,
			StepID:     step.ID,
			Action:     step.Action,
			Handle:     step.Handle,
			TimeoutSec: step.Timeout,
		}
		if step.Action == model.ActionStart {
			cmd.Program = interpolate(step.Command.Program, sess.Vars)
			cmd.Args = make([]string, 0, len(step.Command.Args))
			for _, arg := range step.Command.Args {
				cmd.Args = append(cmd.Args, interpolate(arg, sess.Vars))
			}
			if len(step.Command.Env) > 0 {
				cmd.Env = map[string]string{}
				for k, v := range step.Command.Env {
					cmd.Env[k] = interpolate(v, sess.Vars)
				}
			}
		}
		cmds[aid] = cmd
	}
	return cmds, nil
}

func (s *Server) popNextCommandLocked(agentID string) (model.Command, bool) {
	q := s.queues[agentID]
	if len(q) == 0 {
		return model.Command{}, false
	}
	cmd := q[0]
	s.queues[agentID] = q[1:]
	return cmd, true
}

func (s *Server) depsSatisfied(sess *Session, deps []string) bool {
	for _, dep := range deps {
		if sess.Steps[dep].Status != StepSuccess {
			return false
		}
	}
	return true
}

func (s *Server) hasFailedDep(sess *Session, deps []string) bool {
	for _, dep := range deps {
		if sess.Steps[dep].Status == StepFailed {
			return true
		}
	}
	return false
}

func (s *Server) agentsOnline(agentIDs []string) bool {
	for _, id := range agentIDs {
		if !s.online[id] {
			return false
		}
	}
	return true
}

func (s *Server) isTerminalLocked(sess *Session) bool {
	for _, step := range s.rule.Steps {
		st := sess.Steps[step.ID].Status
		if st != StepSuccess && st != StepFailed {
			return false
		}
	}
	return true
}

func (s *Server) lifecycleStateLocked() string {
	if s.active != nil {
		return "active"
	}
	if s.last != nil && s.last.State == "terminal" {
		return "terminal"
	}
	return "idle"
}

func (s *Server) missingRequiredAgentsLocked() []string {
	missing := make([]string, 0)
	for _, a := range s.rule.Agents {
		if !s.online[a.ID] {
			missing = append(missing, a.ID)
		}
	}
	return missing
}

func interpolate(input string, vars map[string]string) string {
	return varPattern.ReplaceAllStringFunc(input, func(match string) string {
		parts := varPattern.FindStringSubmatch(match)
		if len(parts) < 2 {
			return match
		}
		if v, ok := vars[parts[1]]; ok {
			return v
		}
		return match
	})
}

func (s *Server) recordLocked(sess *Session, ev model.Event) {
	if ev.At.IsZero() {
		ev.At = time.Now()
	}
	sess.Events = append(sess.Events, ev)
	log.Printf("session=%s event kind=%s step=%s handle=%s agent=%s status=%s msg=%s", sess.ID, ev.Kind, ev.StepID, ev.Handle, ev.AgentID, ev.Status, ev.Message)
}

func respondJSON(w http.ResponseWriter, v interface{}) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(v)
}

func respondStatusJSON(w http.ResponseWriter, status int, v interface{}) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}
