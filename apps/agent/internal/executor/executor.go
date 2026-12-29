package executor

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"slices"
	"strconv"
	"time"

	"github.com/kloudview/kloudview/apps/agent/internal/actuator"
	"github.com/kloudview/kloudview/apps/agent/internal/client"
	"github.com/kloudview/kloudview/apps/agent/internal/inventory"
)

type Executor struct {
	allowedServices []string
	terminalUser    string
	// actuator is the privileged helper, or nil on a host that has none.
	// Every action that changes a service, a cluster or an address goes
	// through it; this process holds no privilege to do any of them itself.
	actuator *actuator.Client
}

type limitedBuffer struct {
	bytes.Buffer
	limit int
}

func (b *limitedBuffer) Write(value []byte) (int, error) {
	original := len(value)
	remaining := b.limit - b.Len()
	if remaining > 0 {
		if len(value) > remaining {
			value = value[:remaining]
		}
		_, _ = b.Buffer.Write(value)
	}
	return original, nil
}

func New(allowedServices []string) *Executor { return &Executor{allowedServices: allowedServices} }

func (e *Executor) WithTerminalUser(value string) *Executor {
	e.terminalUser = value
	return e
}

// WithActuator names the privileged helper this host has. Nil leaves the
// executor as it was: service.restart falls back to calling systemctl itself,
// which works only where the agent runs as root, and every action that needs
// the actuator is refused with what to install.
func (e *Executor) WithActuator(client *actuator.Client) *Executor {
	e.actuator = client
	return e
}

// actuatorActions are the operations that only the privileged helper carries
// out. service.restart is not among them: it has a fall-back for hosts
// installed before the actuator existed, where the agent runs as root.
var actuatorActions = map[string]string{
	"service.start":    actuator.ActionServiceStart,
	"service.fence":    actuator.ActionServiceFence,
	"service.unfence":  actuator.ActionServiceUnfence,
	"postgres.promote": actuator.ActionPostgresPromote,
	"vip.add":          actuator.ActionVIPAdd,
	"vip.remove":       actuator.ActionVIPRemove,
	"drill.start":      actuator.ActionDrillStart,
	"drill.status":     actuator.ActionDrillStatus,
	"drill.release":    actuator.ActionDrillRelease,
}

// actuatorRequest turns one operation into the actuator's own request. The
// server says "service" and the actuator says "unit", because one is the
// product's word for the thing an operator watches and the other is systemd's
// for the file it loads; the mapping lives here and nowhere else.
func actuatorRequest(action string, operation client.Operation) actuator.Request {
	parameters := map[string]string{}
	switch action {
	case actuator.ActionServiceRestart, actuator.ActionServiceStart, actuator.ActionServiceFence, actuator.ActionServiceUnfence:
		parameters["unit"] = operation.Parameters["service"]
	case actuator.ActionPostgresPromote:
		parameters["cluster"] = operation.Parameters["cluster"]
		parameters["systemIdentifier"] = operation.Parameters["systemIdentifier"]
		if value := operation.Parameters["minReceiveLsn"]; value != "" {
			parameters["minReceiveLsn"] = value
		}
	case actuator.ActionVIPAdd, actuator.ActionVIPRemove:
		parameters["vip"] = operation.Parameters["vip"]
	case actuator.ActionDrillStart:
		parameters["drill"] = operation.Parameters["drill"]
		parameters["systemIdentifier"] = operation.Parameters["systemIdentifier"]
	case actuator.ActionDrillStatus, actuator.ActionDrillRelease:
		parameters["drill"] = operation.Parameters["drill"]
	}
	body, _ := json.Marshal(parameters)
	return actuator.Request{
		Action: action, Key: operation.IdempotencyKey,
		RunID: operation.RunID, StepID: operation.ID,
		Parameters: body,
	}
}

// askActuator sends one action to the helper, or says what to install when
// this host has none. The refusal names the installer option rather than the
// socket, because installing it is the only thing the reader can do about it.
func (e *Executor) askActuator(action string, operation client.Operation) (string, error) {
	if e.actuator == nil {
		return "", fmt.Errorf("%s needs the KloudView actuator and this host has none; reinstall the agent with --actuator (docs/actuator.md)", operation.Type)
	}
	ctx, cancel := context.WithTimeout(context.Background(), actuator.ClientTimeout)
	defer cancel()
	return e.actuator.Act(ctx, actuatorRequest(action, operation))
}

func (e *Executor) Run(operation client.Operation) (string, error) {
	switch operation.Type {
	case "inventory.refresh":
		result, err := json.Marshal(inventory.Collect(e.allowedServices))
		return string(result), err
	case "service.status", "service.restart":
		service := operation.Parameters["service"]
		if !slices.Contains(e.allowedServices, service) {
			return "", errors.New("service not allowed")
		}
		// A restart goes through the actuator where there is one. The agent
		// account cannot restart anything itself: with the installer's unit
		// settings systemctl is refused by polkit with "Interactive
		// authentication required", so the path below works only on a host
		// where the agent was given root.
		if operation.Type == "service.restart" && e.actuator != nil {
			return e.askActuator(actuator.ActionServiceRestart, operation)
		}
		action := "is-active"
		if operation.Type == "service.restart" {
			action = "restart"
		}
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		output, err := exec.CommandContext(ctx, "systemctl", action, service).CombinedOutput()
		return string(output), err
	case "logs.capture":
		return e.CaptureLogs(
			operation.Parameters["source"],
			operation.Parameters["since"],
			operation.Parameters["until"],
			operation.Parameters["priority"],
			atoiOr(operation.Parameters["lines"], 500),
		)
	default:
		if action, ok := actuatorActions[operation.Type]; ok {
			// The agent checks its own allow list too, even though the
			// actuator's declaration is the real limit: a host that narrowed
			// the agent's list has said something, and this is where it is
			// honoured for the actions that name a unit.
			if _, names := serviceParameterOf(operation.Type); names {
				if !slices.Contains(e.allowedServices, operation.Parameters["service"]) {
					return "", errors.New("service not allowed")
				}
			}
			return e.askActuator(action, operation)
		}
		return "", errors.New("operation not supported")
	}
}

// serviceParameterOf says whether an operation names a unit in its "service"
// parameter, so the agent's own allow list is applied to exactly those.
func serviceParameterOf(operationType string) (string, bool) {
	switch operationType {
	case "service.start", "service.fence", "service.unfence":
		return "service", true
	}
	return "", false
}

func atoiOr(value string, fallback int) int {
	if parsed, err := strconv.Atoi(value); err == nil && parsed > 0 {
		return parsed
	}
	return fallback
}

func (e *Executor) RunTerminal(command string) (string, error) {
	if !terminalCommandAllowed(command) {
		return "", errors.New("command blocked by terminal policy")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	process := exec.CommandContext(ctx, "/bin/sh", "-lc", command)
	process.Env = append(os.Environ(), "TERM=dumb")
	attr, extraEnv, err := e.terminalCredential()
	if err != nil {
		return "", err
	}
	if attr != nil {
		process.SysProcAttr = attr
		process.Env = append(process.Env, extraEnv...)
	}
	output := &limitedBuffer{limit: 1 << 20}
	process.Stdout = output
	process.Stderr = output
	err = process.Run()
	return output.String(), err
}
