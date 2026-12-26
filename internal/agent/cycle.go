package agent

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"reflect"
	"regexp"
	"strings"
	"time"

	"samstarter-agent/internal/agentapi"
	"samstarter-agent/internal/inventory"

	"github.com/google/uuid"
)

const DefaultInterval = time.Hour

type Snapshot struct {
	Machine         agentapi.Machine
	Software        []agentapi.Software
	OperatingSystem agentapi.OperatingSystem
	OperationMode   agentapi.OperationMode
	User            *agentapi.User
}

type Collector interface {
	Collect(context.Context) (Snapshot, error)
}

type API interface {
	PutMachine(context.Context, agentapi.Machine) (agentapi.Response, error)
	Heartbeat(context.Context, string) (agentapi.Response, error)
	GetData(context.Context, string) (agentapi.DataResponse, error)
	PutSoftware(context.Context, string, []agentapi.SoftwareChange) (agentapi.Response, error)
	PutOperatingSystem(context.Context, string, agentapi.OperatingSystem) (agentapi.Response, error)
	PutOperationMode(context.Context, string, string, agentapi.OperationMode) (agentapi.Response, error)
	PutUser(context.Context, string, agentapi.User) (agentapi.Response, error)
	PutProcess(context.Context, agentapi.Process) (agentapi.Response, error)
}

type State struct {
	CompanyID           string                    `json:"companyId"`
	APIBaseURL          string                    `json:"apiBaseUrl"`
	Pending             string                    `json:"pending,omitempty"`
	Machine             *agentapi.Machine         `json:"machine,omitempty"`
	Software            []agentapi.Software       `json:"software,omitempty"`
	OperatingSystem     *agentapi.OperatingSystem `json:"operatingSystem,omitempty"`
	OperationMode       *agentapi.OperationMode   `json:"operationMode,omitempty"`
	RunningProcesses    map[string]bool           `json:"runningProcesses,omitempty"`
	ObservedProcesses   map[string]string         `json:"observedProcesses,omitempty"`
	DeviceID            string                    `json:"deviceId,omitempty"`
	AgentCredential     string                    `json:"agentCredential,omitempty"`
	CredentialExpiresAt time.Time                 `json:"credentialExpiresAt,omitempty"`
}

type Store interface {
	Load() (State, error)
	Save(State) error
}

type ProcessMonitor interface {
	RunningProcesses(context.Context) (map[string]bool, error)
}

type Cycle struct {
	CompanyID        string
	APIBaseURL       string
	Collector        Collector
	API              API
	Store            Store
	ProcessMonitor   ProcessMonitor
	AdoptMachineID   string
	ReconcilePending bool
}

func (cycle *Cycle) Run(ctx context.Context) (time.Duration, error) {
	interval := DefaultInterval
	state, err := cycle.Store.Load()
	if err != nil {
		return interval, err
	}
	storedAPIBaseURL := normalizeAPIBaseURL(state.APIBaseURL)
	currentAPIBaseURL := normalizeAPIBaseURL(cycle.APIBaseURL)
	if state.CompanyID != "" && (state.CompanyID != cycle.CompanyID || storedAPIBaseURL != currentAPIBaseURL) {
		state = State{CompanyID: cycle.CompanyID, APIBaseURL: currentAPIBaseURL}
		if err := cycle.Store.Save(state); err != nil {
			return interval, fmt.Errorf("reset state after company or API endpoint change: %w", err)
		}
	}
	if state.Pending != "" {
		if cycle.ReconcilePending && state.Pending == "machine" && state.Machine != nil {
			if _, err := cycle.API.Heartbeat(ctx, state.Machine.UniqueID); err == nil {
				state.Pending = ""
				if err := cycle.Store.Save(state); err != nil {
					return interval, err
				}
			}
		}
		if state.Pending != "" {
			return interval, fmt.Errorf("previous %s request has an uncertain outcome; reconcile it before continuing", state.Pending)
		}
	}
	state.CompanyID, state.APIBaseURL = cycle.CompanyID, currentAPIBaseURL
	snapshot, err := cycle.Collector.Collect(ctx)
	if err != nil {
		return interval, fmt.Errorf("collect inventory: %w", err)
	}
	snapshot.Machine.CompanyUniqueID = cycle.CompanyID
	snapshot.Machine.UniqueID = agentapi.EmptyID
	if snapshot.Machine.NetworkAdapters == nil {
		snapshot.Machine.NetworkAdapters = []agentapi.NetworkAdapter{}
	}
	if state.Machine != nil {
		snapshot.Machine.UniqueID = state.Machine.UniqueID
	}
	if cycle.AdoptMachineID != "" {
		snapshot.Machine.UniqueID = cycle.AdoptMachineID
	}
	if state.Machine == nil || !reflect.DeepEqual(*state.Machine, snapshot.Machine) {
		if err := cycle.begin(&state, "machine"); err != nil {
			return interval, err
		}
		response, err := cycle.API.PutMachine(ctx, snapshot.Machine)
		if err != nil {
			return interval, fmt.Errorf("send machine: %w", cycle.clearPendingAfterLocalRejection(&state, err))
		}
		if !validID(response.UniqueID) {
			return interval, fmt.Errorf("machine response contains an invalid ID; reconcile before continuing")
		}
		snapshot.Machine.UniqueID = response.UniqueID
		state.Machine = &snapshot.Machine
		if err := cycle.finish(&state); err != nil {
			return interval, err
		}
	} else if _, err := cycle.API.Heartbeat(ctx, state.Machine.UniqueID); err != nil {
		return interval, fmt.Errorf("send heartbeat: %w", err)
	}
	machineID := state.Machine.UniqueID
	data, err := cycle.API.GetData(ctx, machineID)
	if err != nil {
		return interval, fmt.Errorf("get settings: %w", err)
	}
	if data.AgentData != nil && data.AgentData.Interval >= 5000 && data.AgentData.Interval <= 3600000 {
		interval = time.Duration(data.AgentData.Interval) * time.Millisecond
	}
	if err := cycle.monitorProcesses(ctx, &state, data.ObservedProcesses); err != nil {
		return interval, err
	}
	changes := inventory.SoftwareChanges(state.Software, snapshot.Software)
	if len(changes) != 0 {
		if err := cycle.begin(&state, "software"); err != nil {
			return interval, err
		}
		if _, err := cycle.API.PutSoftware(ctx, machineID, changes); err != nil {
			return interval, fmt.Errorf("send software: %w", cycle.clearPendingAfterLocalRejection(&state, err))
		}
		state.Software = snapshot.Software
		if err := cycle.finish(&state); err != nil {
			return interval, err
		}
	}
	snapshot.OperatingSystem.UniqueID = agentapi.EmptyID
	if state.OperatingSystem != nil {
		snapshot.OperatingSystem.UniqueID = state.OperatingSystem.UniqueID
	}
	if state.OperatingSystem == nil || !reflect.DeepEqual(*state.OperatingSystem, snapshot.OperatingSystem) {
		if err := cycle.begin(&state, "operating system"); err != nil {
			return interval, err
		}
		response, err := cycle.API.PutOperatingSystem(ctx, machineID, snapshot.OperatingSystem)
		if err != nil {
			return interval, fmt.Errorf("send operating system: %w", cycle.clearPendingAfterLocalRejection(&state, err))
		}
		if !validID(response.UniqueID) {
			return interval, fmt.Errorf("operating system response contains an invalid ID; reconcile before continuing")
		}
		snapshot.OperatingSystem.UniqueID = response.UniqueID
		state.OperatingSystem = &snapshot.OperatingSystem
		state.OperationMode = nil
		if err := cycle.finish(&state); err != nil {
			return interval, err
		}
	}
	snapshot.OperationMode.EnvironmentVariables = ""
	if state.OperationMode == nil || !reflect.DeepEqual(*state.OperationMode, snapshot.OperationMode) {
		if err := cycle.begin(&state, "operation mode"); err != nil {
			return interval, err
		}
		if _, err := cycle.API.PutOperationMode(ctx, machineID, state.OperatingSystem.UniqueID, snapshot.OperationMode); err != nil {
			return interval, fmt.Errorf("send operation mode: %w", cycle.clearPendingAfterLocalRejection(&state, err))
		}
		state.OperationMode = &snapshot.OperationMode
		if err := cycle.finish(&state); err != nil {
			return interval, err
		}
	}
	if snapshot.User != nil {
		if err := cycle.begin(&state, "user"); err != nil {
			return interval, err
		}
		if _, err := cycle.API.PutUser(ctx, machineID, *snapshot.User); err != nil {
			return interval, fmt.Errorf("send user: %w", cycle.clearPendingAfterLocalRejection(&state, err))
		}
		if err := cycle.finish(&state); err != nil {
			return interval, err
		}
	}
	return interval, nil
}

func (cycle *Cycle) monitorProcesses(ctx context.Context, state *State, observed []agentapi.ObservedProcess) error {
	if cycle.ProcessMonitor == nil || len(observed) == 0 {
		state.ObservedProcesses = nil
		return nil
	}
	runningNames, err := cycle.ProcessMonitor.RunningProcesses(ctx)
	if err != nil {
		return fmt.Errorf("monitor processes: %w", err)
	}
	baseline := state.RunningProcesses == nil
	if state.RunningProcesses == nil {
		state.RunningProcesses = make(map[string]bool)
	}
	patterns := make(map[string]string)
	for _, item := range observed {
		patterns[item.ID] = item.ProcessName
	}
	state.ObservedProcesses = patterns

	for id, pattern := range patterns {
		matches := false
		for name := range runningNames {
			if wildcardMatch(pattern, name) {
				matches = true
				break
			}
		}
		wasRunning := state.RunningProcesses[id]
		state.RunningProcesses[id] = matches
		if baseline || wasRunning == matches {
			continue
		}
		status := 0
		if !matches {
			status = 1
		}
		processName := pattern
		for name := range runningNames {
			if wildcardMatch(pattern, name) {
				processName = name
				break
			}
		}
		if err := cycle.begin(state, "process"); err != nil {
			return err
		}
		if _, err := cycle.API.PutProcess(ctx, agentapi.Process{
			Name:                      processName,
			DateTime:                  time.Now().UTC(),
			Status:                    status,
			MachineObservableUniqueID: id,
		}); err != nil {
			var tooLarge *agentapi.RequestBodyTooLargeError
			if errors.As(err, &tooLarge) {
				state.RunningProcesses[id] = wasRunning
			}
			return fmt.Errorf("send process event: %w", cycle.clearPendingAfterLocalRejection(state, err))
		}
		if err := cycle.finish(state); err != nil {
			return err
		}
	}
	if baseline {
		return cycle.Store.Save(*state)
	}
	return cycle.Store.Save(*state)
}

func wildcardMatch(pattern, name string) bool {
	pattern = strings.TrimSpace(pattern)
	if pattern == "" {
		return false
	}
	expression := "(?i)^" + regexp.QuoteMeta(pattern)
	expression = strings.ReplaceAll(expression, regexp.QuoteMeta("*"), ".*")
	expression = strings.ReplaceAll(expression, regexp.QuoteMeta("?"), ".")
	expression += "$"
	re, err := regexp.Compile(expression)
	return err == nil && re.MatchString(name)
}

func normalizeAPIBaseURL(rawURL string) string {
	value := strings.TrimRight(strings.TrimSpace(rawURL), "/")
	parsed, err := url.Parse(value)
	if err != nil || parsed.Hostname() == "" {
		return value
	}
	hostname := strings.ToLower(parsed.Hostname())
	if hostname == "localhost" {
		hostname = "127.0.0.1"
	}
	port := parsed.Port()
	parsed.Host = hostname
	if port != "" {
		parsed.Host += ":" + port
	}
	return strings.TrimRight(parsed.String(), "/")
}

func (cycle *Cycle) begin(state *State, operation string) error {
	state.Pending = operation
	if err := cycle.Store.Save(*state); err != nil {
		return fmt.Errorf("save pending %s: %w", operation, err)
	}
	return nil
}

func (cycle *Cycle) finish(state *State) error {
	state.Pending = ""
	if err := cycle.Store.Save(*state); err != nil {
		return fmt.Errorf("save completed operation: %w", err)
	}
	return nil
}

func (cycle *Cycle) clearPendingAfterLocalRejection(state *State, err error) error {
	var tooLarge *agentapi.RequestBodyTooLargeError
	if !errors.As(err, &tooLarge) {
		return err
	}
	if finishErr := cycle.finish(state); finishErr != nil {
		return fmt.Errorf("%w (also failed to clear the pending operation: %v)", err, finishErr)
	}
	return err
}

func validID(value string) bool {
	id, err := uuid.Parse(value)
	return err == nil && id != uuid.Nil
}
