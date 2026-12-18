package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

func TestLoadConfigRequiresExplicitHTTP(t *testing.T) {
	directory := t.TempDir()
	path := filepath.Join(directory, "config.json")
	state := filepath.Join(directory, "state.json")
	encodedState, err := json.Marshal(state)
	if err != nil {
		t.Fatal(err)
	}
	body := `{"apiBaseUrl":"http://localhost:18081/agent/api","companyId":"11111111-1111-4111-8111-111111111111","stateFile":` + string(encodedState) + `}`
	if err := os.WriteFile(path, []byte(body), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := loadConfig(path); err == nil {
		t.Fatal("HTTP unexpectedly accepted")
	}
	body = body[:len(body)-1] + `,"allowHttp":true}`
	if err := os.WriteFile(path, []byte(body), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := loadConfig(path); err != nil {
		t.Fatal(err)
	}
}

func TestStateLockPreventsSecondAgent(t *testing.T) {
	path := filepath.Join(t.TempDir(), "state.json")
	first, err := lockState(path)
	if err != nil {
		t.Fatal(err)
	}
	defer first.Close()
	second, err := lockState(path)
	if err == nil {
		second.Close()
		t.Fatal("second lock succeeded")
	}
}

func TestWriteInstallerConfig(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.json")
	if err := writeInstallerConfig(path, "https://example.invalid/agent/api", "test-enrollment-code", false); err != nil {
		t.Fatal(err)
	}
	settings, err := loadConfig(path)
	if err != nil {
		t.Fatal(err)
	}
	if settings.APIBaseURL != "https://example.invalid/agent/api" {
		t.Fatalf("unexpected settings: %+v", settings)
	}
	if err := writeInstallerConfig(filepath.Join(t.TempDir(), "http.json"), "http://localhost:18081/agent/api", "test-enrollment-code", false); err == nil {
		t.Fatal("plain HTTP unexpectedly accepted")
	}
}
