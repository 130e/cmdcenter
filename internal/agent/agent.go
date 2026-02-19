package agent

import (
	"bytes"
	"encoding/json"
	"fmt"
	"log"
	"net/http"
	"os"
	"os/exec"
	"os/signal"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/130e/cmdcenter/internal/model"
)

type proc struct {
	cmd     *exec.Cmd
	stopped bool
}

type Runner struct {
	id       string
	runName  string
	token    string
	baseURL  string
	oneShot  bool
	initVars map[string]string
	autoInit bool
	client   *http.Client

	mu      sync.Mutex
	running map[string]*proc
	once    sync.Once
}

func New(id, runName, token, baseURL string, oneShot bool, autoInit bool, initVars map[string]string) *Runner {
	return &Runner{
		id:       id,
		runName:  runName,
		token:    token,
		baseURL:  strings.TrimRight(baseURL, "/"),
		oneShot:  oneShot,
		initVars: initVars,
		autoInit: autoInit,
		client:   &http.Client{Timeout: 20 * time.Second},
		running:  map[string]*proc{},
	}
}

func (r *Runner) Start() error {
	sigCh := make(chan os.Signal, 1)
	signal.Notify(sigCh, syscall.SIGINT, syscall.SIGTERM, syscall.SIGHUP, syscall.SIGQUIT)
	defer signal.Stop(sigCh)
	go func() {
		sig := <-sigCh
		r.shutdown(sig.String())
	}()

	if err := r.register(); err != nil {
		return err
	}
	if r.autoInit {
		if err := r.sendInit(); err != nil {
			return err
		}
	}

	seenActive := false
	for {
		cmd, err := r.poll()
		if err != nil {
			log.Printf("poll failed: %v", err)
			time.Sleep(1 * time.Second)
			continue
		}
		if cmd.SessionState == "active" {
			seenActive = true
		}
		if cmd.Type == "" || cmd.Type == "noop" {
			if r.oneShot && seenActive && cmd.SessionState == "terminal" {
				return nil
			}
			continue
		}
		r.handleCommand(cmd)
	}
}

func (r *Runner) register() error {
	body := model.AgentRegister{
		AgentID: r.id,
		Token:   r.token,
		RunName: r.runName,
	}
	return r.postJSON("/register", body, nil)
}

func (r *Runner) sendInit() error {
	ev := model.Event{
		AgentID: r.id,
		Token:   r.token,
		RunName: r.runName,
		Kind:    "init",
		Vars:    r.initVars,
	}
	return r.postJSON("/event", ev, nil)
}

func (r *Runner) poll() (model.Command, error) {
	body := model.AgentPoll{
		AgentID: r.id,
		Token:   r.token,
		RunName: r.runName,
	}
	var cmd model.Command
	err := r.postJSON("/poll", body, &cmd)
	return cmd, err
}

func (r *Runner) handleCommand(c model.Command) {
	switch c.Action {
	case model.ActionStart:
		r.startHandle(c)
	case model.ActionStop:
		r.stopHandle(c)
	case model.ActionExit:
		r.stopAll()
		r.report(model.Event{RunName: r.runName, AgentID: r.id, StepID: c.StepID, Kind: "step_finished", Status: "success"})
	default:
		log.Printf("unknown action %q", c.Action)
	}
}

func (r *Runner) startHandle(c model.Command) {
	r.mu.Lock()
	if _, exists := r.running[c.Handle]; exists {
		r.mu.Unlock()
		r.report(model.Event{RunName: r.runName, AgentID: r.id, StepID: c.StepID, Kind: "step_finished", Status: "failed", Message: "handle already running"})
		return
	}
	r.mu.Unlock()

	cmd := exec.Command(c.Program, c.Args...)
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Env = append(os.Environ(), flattenEnv(c.Env)...)
	cmd.Stdout = os.Stdout
	cmd.Stderr = os.Stderr

	if err := cmd.Start(); err != nil {
		r.report(model.Event{RunName: r.runName, AgentID: r.id, Handle: c.Handle, Kind: "handle_update", Status: "failed", Message: err.Error()})
		r.report(model.Event{RunName: r.runName, AgentID: r.id, StepID: c.StepID, Kind: "step_finished", Status: "failed", Message: err.Error()})
		return
	}

	r.mu.Lock()
	r.running[c.Handle] = &proc{cmd: cmd}
	r.mu.Unlock()

	r.report(model.Event{RunName: r.runName, AgentID: r.id, Handle: c.Handle, Kind: "handle_update", Status: "running"})
	r.report(model.Event{RunName: r.runName, AgentID: r.id, StepID: c.StepID, Kind: "step_finished", Status: "success"})

	go r.watchHandle(c.Handle)
}

func (r *Runner) watchHandle(handle string) {
	r.mu.Lock()
	p, ok := r.running[handle]
	r.mu.Unlock()
	if !ok {
		return
	}

	err := p.cmd.Wait()
	r.mu.Lock()
	delete(r.running, handle)
	stopped := p.stopped
	r.mu.Unlock()

	status := "success"
	msg := ""
	exitCode := 0
	if err != nil {
		status = "failed"
		msg = err.Error()
		if ee, ok := err.(*exec.ExitError); ok {
			exitCode = ee.ExitCode()
		}
	}
	if stopped {
		status = "stopped"
	}

	r.report(model.Event{
		RunName:  r.runName,
		AgentID:  r.id,
		Handle:   handle,
		Kind:     "handle_update",
		Status:   status,
		Message:  msg,
		ExitCode: exitCode,
	})
}

func (r *Runner) stopHandle(c model.Command) {
	r.mu.Lock()
	p, ok := r.running[c.Handle]
	if ok {
		p.stopped = true
	}
	r.mu.Unlock()
	if !ok {
		r.report(model.Event{RunName: r.runName, AgentID: r.id, StepID: c.StepID, Kind: "step_finished", Status: "success", Message: "already_exited"})
		return
	}

	killPG(p.cmd)
	r.report(model.Event{RunName: r.runName, AgentID: r.id, StepID: c.StepID, Kind: "step_finished", Status: "success"})
}

func (r *Runner) stopAll() {
	r.mu.Lock()
	keys := make([]string, 0, len(r.running))
	for k := range r.running {
		keys = append(keys, k)
		if p, ok := r.running[k]; ok {
			p.stopped = true
		}
	}
	r.mu.Unlock()

	for _, k := range keys {
		r.mu.Lock()
		p, ok := r.running[k]
		r.mu.Unlock()
		if ok {
			killPG(p.cmd)
		}
	}
}

func killPG(cmd *exec.Cmd) {
	if cmd == nil || cmd.Process == nil {
		return
	}
	pid := cmd.Process.Pid
	_ = syscall.Kill(-pid, syscall.SIGTERM)
	time.Sleep(1 * time.Second)
	_ = syscall.Kill(-pid, syscall.SIGKILL)
}

func flattenEnv(env map[string]string) []string {
	out := make([]string, 0, len(env))
	for k, v := range env {
		out = append(out, fmt.Sprintf("%s=%s", k, v))
	}
	return out
}

func parsePayload(s string) map[string]string {
	out := map[string]string{}
	if s == "" {
		return out
	}
	for _, part := range strings.Split(s, ",") {
		part = strings.TrimSpace(part)
		if part == "" {
			continue
		}
		kv := strings.SplitN(part, "=", 2)
		if len(kv) != 2 {
			continue
		}
		out[strings.TrimSpace(kv[0])] = strings.TrimSpace(kv[1])
	}
	return out
}

func (r *Runner) report(ev model.Event) {
	ev.Token = r.token
	if ev.At.IsZero() {
		ev.At = time.Now()
	}
	if err := r.postJSON("/event", ev, nil); err != nil {
		log.Printf("report failed: %v", err)
	}
}

func (r *Runner) postJSON(path string, in interface{}, out interface{}) error {
	b, err := json.Marshal(in)
	if err != nil {
		return err
	}
	resp, err := r.client.Post(r.baseURL+path, "application/json", bytes.NewReader(b))
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 300 {
		return fmt.Errorf("%s: status %s", path, resp.Status)
	}
	if out != nil {
		if err := json.NewDecoder(resp.Body).Decode(out); err != nil {
			return err
		}
	}
	return nil
}

func ParsePayloadArg(s string) map[string]string {
	return parsePayload(s)
}

func (r *Runner) shutdown(reason string) {
	r.once.Do(func() {
		r.report(model.Event{
			RunName: r.runName,
			AgentID: r.id,
			Kind:    "agent_exit",
			Status:  "stopped",
			Message: "agent exiting: " + reason,
		})
		r.stopAll()
		os.Exit(0)
	})
}
