package agentapi

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestPutMachineUsesAgentAPIContract(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		if request.Method != http.MethodPut || request.URL.Path != "/agent/api/machines" || request.URL.Query().Get("api-version") != "1.0" {
			t.Errorf("unexpected request: %s %s", request.Method, request.URL.String())
		}
		var payload struct {
			Machine Machine `json:"machine"`
		}
		if err := json.NewDecoder(request.Body).Decode(&payload); err != nil {
			t.Fatal(err)
		}
		if payload.Machine.Name != "Ordinateur-é" || payload.Machine.UniqueID != EmptyID || payload.Machine.Processor.Manufacturer.Name != "Acme" {
			t.Errorf("unexpected machine payload: %+v", payload.Machine)
		}
		writer.Header().Set("Content-Type", "application/json")
		_, _ = writer.Write([]byte(`{"code":0,"uniqueId":"9c788cbb-b275-442e-9687-e90252f8943a"}`))
	}))
	defer server.Close()
	client, err := New(server.URL + "/agent/api/")
	if err != nil {
		t.Fatal(err)
	}
	response, err := client.PutMachine(context.Background(), Machine{Name: "Ordinateur-é", UniqueID: EmptyID, Processor: Processor{Manufacturer: Manufacturer{Name: "Acme"}}, NetworkAdapters: []NetworkAdapter{}})
	if err != nil || response.UniqueID != "9c788cbb-b275-442e-9687-e90252f8943a" {
		t.Fatalf("unexpected result: %+v, %v", response, err)
	}
}

func TestAdditionalAgentEndpoints(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		if request.URL.Query().Get("api-version") != "1.0" {
			t.Errorf("missing API version: %s", request.URL.String())
		}
		writer.Header().Set("Content-Type", "application/json")
		switch request.URL.Path {
		case "/agent/api/machines/machine-id":
			if request.Method != http.MethodGet {
				t.Errorf("unexpected method: %s", request.Method)
			}
			_, _ = writer.Write([]byte(`{"code":0,"agentData":{"interval":60000},"observedProcesses":[{"id":"process-id","processName":"app.exe"}]}`))
		case "/agent/api/machines/activity/machine-id":
			if request.Method != http.MethodPost {
				t.Errorf("unexpected method: %s", request.Method)
			}
			_, _ = writer.Write([]byte(`{"code":21,"message":"disabled"}`))
		case "/agent/api/operationSystems", "/agent/api/operationSystems/operationMode", "/agent/api/users", "/agent/api/processes":
			if request.Method != http.MethodPut {
				t.Errorf("unexpected method: %s", request.Method)
			}
			var payload map[string]any
			if err := json.NewDecoder(request.Body).Decode(&payload); err != nil {
				t.Error(err)
			}
			if request.URL.Path == "/agent/api/operationSystems/operationMode" {
				mode := payload["operationMode"].(map[string]any)
				if mode["environmentVariables"] != "" {
					t.Error("environment variables must not be sent")
				}
			}
			_, _ = writer.Write([]byte(`{"code":0}`))
		default:
			t.Errorf("unexpected path: %s", request.URL.Path)
			writer.WriteHeader(http.StatusNotFound)
		}
	}))
	defer server.Close()
	client, err := New(server.URL + "/agent/api")
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	data, err := client.GetData(ctx, "machine-id")
	if err != nil || data.AgentData == nil || data.AgentData.Interval != 60000 || len(data.ObservedProcesses) != 1 {
		t.Fatalf("unexpected machine settings: %+v, %v", data, err)
	}
	_, err = client.Heartbeat(ctx, "machine-id")
	var apiError *APIError
	if !errors.As(err, &apiError) || apiError.Code != 21 {
		t.Fatalf("expected disabled-machine API error, got %v", err)
	}
	if _, err = client.PutOperatingSystem(ctx, "machine-id", OperatingSystem{UniqueID: EmptyID}); err != nil {
		t.Fatal(err)
	}
	if _, err = client.PutOperationMode(ctx, "machine-id", "os-id", OperationMode{EnvironmentVariables: "sensitive"}); err != nil {
		t.Fatal(err)
	}
	if _, err = client.PutUser(ctx, "machine-id", User{UserName: "user"}); err != nil {
		t.Fatal(err)
	}
	if _, err = client.PutProcess(ctx, Process{DateTime: time.Now().UTC(), Status: 0}); err != nil {
		t.Fatal(err)
	}
}

func TestPutSoftwareReportsAPIErrors(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		var payload struct {
			MachineUniqueID string           `json:"machineUniqueId"`
			Softwares       []SoftwareChange `json:"softwares"`
		}
		if err := json.NewDecoder(request.Body).Decode(&payload); err != nil {
			t.Fatal(err)
		}
		if request.URL.Path != "/agent/api/softwares" || payload.MachineUniqueID != "machine-id" || len(payload.Softwares) != 1 || payload.Softwares[0].Status != 1 {
			t.Errorf("unexpected software payload: %+v", payload)
		}
		_, _ = writer.Write([]byte(`{"code":22,"message":"quota reached"}`))
	}))
	defer server.Close()
	client, err := New(server.URL + "/agent/api")
	if err != nil {
		t.Fatal(err)
	}
	response, err := client.PutSoftware(context.Background(), "machine-id", []SoftwareChange{{Software: Software{Name: "Example"}, Status: 1}})
	if err == nil || response.Code != 22 {
		t.Fatalf("expected API error, got %+v, %v", response, err)
	}
}

func TestPutSoftwareRejectsOversizedRequestBeforeSending(t *testing.T) {
	var requests int
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		requests++
		writer.WriteHeader(http.StatusNoContent)
	}))
	defer server.Close()
	client, err := New(server.URL)
	if err != nil {
		t.Fatal(err)
	}

	_, err = client.PutSoftware(context.Background(), "machine-id", []SoftwareChange{{
		Software: Software{Name: strings.Repeat("x", maxRequestBodyBytes)},
		Status:   1,
	}})
	var tooLarge *RequestBodyTooLargeError
	if !errors.As(err, &tooLarge) || tooLarge.Limit != maxRequestBodyBytes || tooLarge.Size <= tooLarge.Limit {
		t.Fatalf("expected oversized body error, got %v", err)
	}
	if requests != 0 {
		t.Fatalf("oversized request reached the server %d times", requests)
	}
}

func TestEnrollReportsHTTPServiceErrors(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		writer.WriteHeader(http.StatusInternalServerError)
		_, _ = writer.Write([]byte("service unavailable"))
	}))
	defer server.Close()
	client, err := New(server.URL)
	if err != nil {
		t.Fatal(err)
	}

	_, err = client.Enroll(context.Background(), EnrollmentRequest{EnrollmentCode: "code"})
	if err == nil || !strings.Contains(err.Error(), "HTTP 500") {
		t.Fatalf("expected HTTP 500 enrollment error, got %v", err)
	}
}
