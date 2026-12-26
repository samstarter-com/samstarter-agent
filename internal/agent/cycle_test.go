package agent

import (
	"context"
	"errors"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"samstarter-agent/internal/agentapi"
)

const machineID = "11111111-1111-4111-8111-111111111111"
const systemID = "22222222-2222-4222-8222-222222222222"

type fakeCollector struct{}

func (fakeCollector) Collect(context.Context) (Snapshot, error) {
	return Snapshot{
		Machine:         agentapi.Machine{Name: "test"},
		Software:        []agentapi.Software{{Name: "synthetic"}},
		OperatingSystem: agentapi.OperatingSystem{Name: "test OS"},
		OperationMode:   agentapi.OperationMode{EnvironmentVariables: "secret"},
	}, nil
}

type fakeAPI struct {
	softwareCalls     int
	machineCalls      int
	heartbeats        int
	processCalls      int
	processEvents     []agentapi.Process
	machineIDs        []string
	failSoftware      bool
	oversizedSoftware bool
	mode              agentapi.OperationMode
	data              agentapi.DataResponse
}

func (api *fakeAPI) PutMachine(_ context.Context, machine agentapi.Machine) (agentapi.Response, error) {
	api.machineCalls++
	api.machineIDs = append(api.machineIDs, machine.UniqueID)
	if machine.NetworkAdapters == nil {
		return agentapi.Response{}, errors.New("missing adapters")
	}
	return agentapi.Response{UniqueID: machineID}, nil
}
func (api *fakeAPI) Heartbeat(context.Context, string) (agentapi.Response, error) {
	api.heartbeats++
	return agentapi.Response{}, nil
}
func (api *fakeAPI) GetData(context.Context, string) (agentapi.DataResponse, error) {
	if api.data.AgentData == nil {
		api.data.AgentData = &struct {
			Interval int `json:"interval"`
		}{Interval: 60}
	}
	return api.data, nil
}
func (api *fakeAPI) PutSoftware(context.Context, string, []agentapi.SoftwareChange) (agentapi.Response, error) {
	api.softwareCalls++
	if api.oversizedSoftware {
		return agentapi.Response{}, &agentapi.RequestBodyTooLargeError{Size: 5 << 20, Limit: 4 << 20}
	}
	if api.failSoftware {
		return agentapi.Response{}, errors.New("connection lost")
	}
	return agentapi.Response{}, nil
}
func (api *fakeAPI) PutOperatingSystem(context.Context, string, agentapi.OperatingSystem) (agentapi.Response, error) {
	return agentapi.Response{UniqueID: systemID}, nil
}
func (api *fakeAPI) PutOperationMode(_ context.Context, _, _ string, mode agentapi.OperationMode) (agentapi.Response, error) {
	api.mode = mode
	return agentapi.Response{}, nil
}
func (api *fakeAPI) PutUser(context.Context, string, agentapi.User) (agentapi.Response, error) {
	return agentapi.Response{}, nil
}
func (api *fakeAPI) PutProcess(_ context.Context, event agentapi.Process) (agentapi.Response, error) {
	api.processCalls++
	api.processEvents = append(api.processEvents, event)
	return agentapi.Response{}, nil
}

func TestCyclePersistsAndDoesNotResendUnchangedInventory(t *testing.T) {
	api := &fakeAPI{}
	store := FileStore{Path: filepath.Join(t.TempDir(), "state.json")}
	cycle := Cycle{CompanyID: "company", APIBaseURL: "http://test", Collector: fakeCollector{}, API: api, Store: store}
	for attempt := 0; attempt < 2; attempt++ {
		interval, err := cycle.Run(context.Background())
		if err != nil {
			t.Fatal(err)
		}
		if interval != time.Hour {
			t.Fatalf("unsafe server interval: %v", interval)
		}
	}
	if api.machineCalls != 1 || api.softwareCalls != 1 || api.heartbeats != 1 {
		t.Fatalf("unexpected calls: %+v", api)
	}
	if api.mode.EnvironmentVariables != "" {
		t.Fatal("environment variables were sent")
	}
	state, err := store.Load()
	if err != nil || state.Pending != "" || state.Machine.UniqueID != machineID {
		t.Fatalf("unexpected state: %+v, %v", state, err)
	}
}

type fakeProcessMonitor struct {
	running map[string]bool
}

func (monitor fakeProcessMonitor) RunningProcesses(context.Context) (map[string]bool, error) {
	return monitor.running, nil
}

func TestCycleReportsProcessTransitions(t *testing.T) {
	api := &fakeAPI{data: agentapi.DataResponse{ObservedProcesses: []agentapi.ObservedProcess{{ID: "observable-id", ProcessName: "myapp*.exe"}}}}
	store := FileStore{Path: filepath.Join(t.TempDir(), "state.json")}
	monitor := &fakeProcessMonitor{running: map[string]bool{}}
	cycle := Cycle{CompanyID: "company", APIBaseURL: "http://test", Collector: fakeCollector{}, API: api, Store: store, ProcessMonitor: monitor}
	if _, err := cycle.Run(context.Background()); err != nil {
		t.Fatal(err)
	}
	monitor.running = map[string]bool{"myapp.exe": true}
	if _, err := cycle.Run(context.Background()); err != nil {
		t.Fatal(err)
	}
	monitor.running = map[string]bool{}
	if _, err := cycle.Run(context.Background()); err != nil {
		t.Fatal(err)
	}
	if len(api.processEvents) != 2 {
		t.Fatalf("expected 2 process events, got %d", len(api.processEvents))
	}
	if api.processEvents[0].Status != 0 || api.processEvents[1].Status != 1 {
		t.Fatalf("unexpected process statuses: %+v", api.processEvents)
	}
}

func TestCycleResetsStateAfterCompanyOrEndpointChange(t *testing.T) {
	api := &fakeAPI{}
	store := FileStore{Path: filepath.Join(t.TempDir(), "state.json")}
	oldMachine := agentapi.Machine{UniqueID: machineID, Name: "old machine"}
	if err := store.Save(State{CompanyID: "old-company", APIBaseURL: "http://old-endpoint", Pending: "software", Machine: &oldMachine}); err != nil {
		t.Fatal(err)
	}
	cycle := Cycle{CompanyID: "new-company", APIBaseURL: "http://new-endpoint", Collector: fakeCollector{}, API: api, Store: store}
	if _, err := cycle.Run(context.Background()); err != nil {
		t.Fatal(err)
	}
	state, err := store.Load()
	if err != nil {
		t.Fatal(err)
	}
	if state.CompanyID != "new-company" || state.APIBaseURL != "http://new-endpoint" {
		t.Fatalf("state was not migrated: %+v", state)
	}
	if state.Pending != "" || state.Machine == nil {
		t.Fatalf("unexpected state after reset and registration: %+v", state)
	}
}

func TestNormalizeAPIBaseURLTreatsLoopbackAliasesEqual(t *testing.T) {
	if normalizeAPIBaseURL("http://localhost:18081/agent/api") != normalizeAPIBaseURL("http://127.0.0.1:18081/agent/api") {
		t.Fatal("loopback API aliases were not normalized")
	}
}

func TestCycleAdoptsExistingMachineID(t *testing.T) {
	api := &fakeAPI{}
	store := FileStore{Path: filepath.Join(t.TempDir(), "state.json")}
	cycle := Cycle{CompanyID: "company", APIBaseURL: "http://test", Collector: fakeCollector{}, API: api, Store: store, AdoptMachineID: machineID}
	if _, err := cycle.Run(context.Background()); err != nil {
		t.Fatal(err)
	}
	if len(api.machineIDs) == 0 || api.machineIDs[0] != machineID {
		t.Fatalf("machine was not adopted: %+v", api.machineIDs)
	}
}

func TestCycleReconcilesUncertainMachine(t *testing.T) {
	api := &fakeAPI{}
	store := FileStore{Path: filepath.Join(t.TempDir(), "state.json")}
	machine := agentapi.Machine{UniqueID: machineID, Name: "test"}
	if err := store.Save(State{CompanyID: "company", APIBaseURL: "http://test", Pending: "machine", Machine: &machine}); err != nil {
		t.Fatal(err)
	}
	cycle := Cycle{CompanyID: "company", APIBaseURL: "http://test", Collector: fakeCollector{}, API: api, Store: store, ReconcilePending: true}
	if _, err := cycle.Run(context.Background()); err != nil {
		t.Fatal(err)
	}
	state, err := store.Load()
	if err != nil || state.Pending != "" {
		t.Fatalf("machine pending state was not reconciled: %+v, %v", state, err)
	}
}

func TestCycleDoesNotRetryUncertainSoftware(t *testing.T) {
	api := &fakeAPI{failSoftware: true}
	store := FileStore{Path: filepath.Join(t.TempDir(), "state.json")}
	cycle := Cycle{CompanyID: "company", APIBaseURL: "http://test", Collector: fakeCollector{}, API: api, Store: store}
	if _, err := cycle.Run(context.Background()); err == nil {
		t.Fatal("expected failure")
	}
	api.failSoftware = false
	if _, err := cycle.Run(context.Background()); err == nil || !strings.Contains(err.Error(), "uncertain") {
		t.Fatalf("expected reconciliation error, got %v", err)
	}
	if api.softwareCalls != 1 {
		t.Fatalf("software was retried %d times", api.softwareCalls)
	}
}

func TestCycleClearsPendingForRequestRejectedBeforeSending(t *testing.T) {
	api := &fakeAPI{oversizedSoftware: true}
	store := FileStore{Path: filepath.Join(t.TempDir(), "state.json")}
	cycle := Cycle{CompanyID: "company", APIBaseURL: "http://test", Collector: fakeCollector{}, API: api, Store: store}
	if _, err := cycle.Run(context.Background()); err == nil {
		t.Fatal("expected oversized request error")
	}
	state, err := store.Load()
	if err != nil || state.Pending != "" {
		t.Fatalf("known local rejection left operation pending: %+v, %v", state, err)
	}

	api.oversizedSoftware = false
	if _, err := cycle.Run(context.Background()); err != nil {
		t.Fatalf("cycle did not recover after local rejection: %v", err)
	}
	if api.softwareCalls != 2 {
		t.Fatalf("expected retry after local rejection, got %d calls", api.softwareCalls)
	}
}
