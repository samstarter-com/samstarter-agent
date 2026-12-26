package agentapi

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"samstarter-agent/internal/agentidentity"

	"github.com/google/uuid"
)

const EmptyID = "00000000-0000-0000-0000-000000000000"
const maxRequestBodyBytes = 4 << 20

type Client struct {
	baseURL    string
	http       *http.Client
	identity   *agentidentity.Identity
	deviceID   string
	credential string
}

type EnrollmentRequest struct {
	EnrollmentCode  string `json:"enrollmentCode"`
	MachineUniqueID string `json:"machineUniqueId"`
	MachineName     string `json:"machineName"`
	PublicKey       string `json:"publicKey"`
}

type EnrollmentResponse struct {
	Response
	CompanyUniqueID     string    `json:"companyUniqueId"`
	MachineUniqueID     string    `json:"machineUniqueId"`
	Credential          string    `json:"credential"`
	CredentialExpiresAt time.Time `json:"credentialExpiresAt"`
}

type Response struct {
	Code     int    `json:"code"`
	Message  string `json:"message"`
	UniqueID string `json:"uniqueId"`
}

type Manufacturer struct {
	Name string `json:"name"`
}

type Processor struct {
	Is64BitProcess    bool         `json:"is64BitProcess"`
	Manufacturer      Manufacturer `json:"manufacturer"`
	ProcessorID       string       `json:"processorId"`
	DeviceID          string       `json:"deviceID"`
	SocketDesignation string       `json:"socketDesignation"`
}

type NetworkAdapter struct {
	Caption   string `json:"caption"`
	MacAdress string `json:"macAdress"`
}

type Machine struct {
	CompanyUniqueID           string           `json:"companyUniqueId"`
	UniqueID                  string           `json:"uniqueId"`
	Name                      string           `json:"name"`
	MonitorCount              int              `json:"monitorCount"`
	MonitorsSameDisplayFormat bool             `json:"monitorsSameDisplayFormat"`
	MouseButtons              int              `json:"mouseButtons"`
	ScreenOrientation         string           `json:"screenOrientation"`
	ProcessorCount            int              `json:"processorCount"`
	MemoryTotalCapacity       float64          `json:"memoryTotalCapacity"`
	Processor                 Processor        `json:"processor"`
	NetworkAdapters           []NetworkAdapter `json:"networkAdapters"`
}

type Publisher struct {
	Name string `json:"name"`
}

type Software struct {
	Name             string     `json:"name"`
	Publisher        *Publisher `json:"publisher"`
	InstallDate      string     `json:"installDate"`
	Version          string     `json:"version"`
	SystemComponent  string     `json:"systemComponent"`
	WindowsInstaller string     `json:"windowsInstaller"`
	ReleaseType      string     `json:"releaseType"`
}

type SoftwareChange struct {
	Software Software `json:"software"`
	Status   int      `json:"status"`
}

type OperatingSystem struct {
	Name                 string `json:"name"`
	Version              string `json:"version"`
	MaxNumberOfProcesses uint32 `json:"maxNumberOfProcesses"`
	MaxProcessMemorySize uint64 `json:"maxProcessMemorySize"`
	Architecture         string `json:"architecture"`
	BuildNumber          string `json:"buildNumber"`
	UniqueID             string `json:"uniqueId"`
}

type OperationMode struct {
	BootMode             string `json:"bootMode"`
	EnvironmentVariables string `json:"environmentVariables"`
	LogicalDrives        string `json:"logicalDrives"`
	Secure               bool   `json:"secure"`
	SerialNumber         string `json:"serialNumber"`
	SystemDirectory      string `json:"systemDirectory"`
}

type User struct {
	UserDomainName string `json:"userDomainName"`
	UserName       string `json:"userName"`
	IsEmpty        bool   `json:"isEmpty"`
}

type ObservedProcess struct {
	ID          string `json:"id"`
	ProcessName string `json:"processName"`
}

type DataResponse struct {
	Response
	ObservedProcesses []ObservedProcess `json:"observedProcesses"`
	AgentData         *struct {
		Interval int `json:"interval"`
	} `json:"agentData"`
}

type Process struct {
	Name                      string    `json:"name"`
	DateTime                  time.Time `json:"dateTime"`
	Status                    int       `json:"status"`
	MachineObservableUniqueID string    `json:"machineObservableUniqueId"`
}

type APIError struct {
	Code    int
	Message string
}

type RequestBodyTooLargeError struct {
	Size  int
	Limit int
}

func (err *RequestBodyTooLargeError) Error() string {
	return fmt.Sprintf("agent API request body is %d bytes; maximum is %d bytes", err.Size, err.Limit)
}

func (err *APIError) Error() string {
	return fmt.Sprintf("agent API returned code %d: %s", err.Code, err.Message)
}

func New(baseURL string) (*Client, error) {
	parsed, err := url.Parse(baseURL)
	if err != nil || parsed == nil || parsed.Host == "" || parsed.User != nil || (parsed.Scheme != "http" && parsed.Scheme != "https") || parsed.RawQuery != "" || parsed.Fragment != "" {
		return nil, fmt.Errorf("invalid agent API base URL")
	}
	return &Client{baseURL: strings.TrimRight(baseURL, "/"), http: &http.Client{
		Timeout:       30 * time.Second,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}}, nil
}

func (client *Client) SetAgentIdentity(identity *agentidentity.Identity, deviceID, credential string) {
	client.identity = identity
	client.deviceID = deviceID
	client.credential = credential
}

func (client *Client) Enroll(ctx context.Context, request EnrollmentRequest) (EnrollmentResponse, error) {
	var result EnrollmentResponse
	body, err := json.Marshal(request)
	if err != nil {
		return result, fmt.Errorf("encode enrollment request: %w", err)
	}
	if err := validateRequestBodySize(len(body)); err != nil {
		return result, err
	}
	httpRequest, err := http.NewRequestWithContext(ctx, http.MethodPost, client.baseURL+"/enrollment/start?api-version=1.0", bytes.NewReader(body))
	if err != nil {
		return result, fmt.Errorf("create enrollment request: %w", err)
	}
	httpRequest.Header.Set("Content-Type", "application/json")
	httpRequest.Header.Set("Accept", "application/json")
	response, err := client.http.Do(httpRequest)
	if err != nil {
		return result, fmt.Errorf("send enrollment request: %w", err)
	}
	defer response.Body.Close()
	if response.StatusCode < 200 || response.StatusCode >= 300 {
		return result, fmt.Errorf("agent enrollment returned HTTP %d", response.StatusCode)
	}
	if err := json.NewDecoder(response.Body).Decode(&result); err != nil {
		return result, fmt.Errorf("decode enrollment response: %w", err)
	}
	if result.Code != 0 || result.CompanyUniqueID == "" || result.MachineUniqueID == "" || result.Credential == "" {
		return result, fmt.Errorf("agent enrollment failed")
	}
	return result, nil
}

func (client *Client) PutMachine(ctx context.Context, machine Machine) (Response, error) {
	return client.put(ctx, "/machines", struct {
		Machine Machine `json:"machine"`
	}{machine})
}

func (client *Client) PutSoftware(ctx context.Context, machineID string, changes []SoftwareChange) (Response, error) {
	return client.put(ctx, "/softwares", struct {
		MachineUniqueID string           `json:"machineUniqueId"`
		Softwares       []SoftwareChange `json:"softwares"`
	}{machineID, changes})
}

func (client *Client) PutOperatingSystem(ctx context.Context, machineID string, operatingSystem OperatingSystem) (Response, error) {
	return client.put(ctx, "/operationSystems", struct {
		MachineUniqueID string          `json:"machineUniqueId"`
		OperationSystem OperatingSystem `json:"operationSystem"`
	}{machineID, operatingSystem})
}

func (client *Client) PutOperationMode(ctx context.Context, machineID, operatingSystemID string, mode OperationMode) (Response, error) {
	mode.EnvironmentVariables = ""
	return client.put(ctx, "/operationSystems/operationMode", struct {
		MachineUniqueID         string        `json:"machineUniqueId"`
		OperationSystemUniqueID string        `json:"operationSystemUniqueId"`
		OperationMode           OperationMode `json:"operationMode"`
	}{machineID, operatingSystemID, mode})
}

func (client *Client) PutUser(ctx context.Context, machineID string, user User) (Response, error) {
	return client.put(ctx, "/users", struct {
		MachineUniqueID string `json:"machineUniqueId"`
		User            User   `json:"user"`
	}{machineID, user})
}

func (client *Client) PutProcess(ctx context.Context, process Process) (Response, error) {
	return client.put(ctx, "/processes", struct {
		Process Process `json:"process"`
	}{process})
}

func (client *Client) Heartbeat(ctx context.Context, machineID string) (Response, error) {
	var result Response
	err := client.request(ctx, http.MethodPost, "/machines/activity/"+url.PathEscape(machineID), nil, &result)
	return result, err
}

func (client *Client) GetData(ctx context.Context, machineID string) (DataResponse, error) {
	var result DataResponse
	err := client.request(ctx, http.MethodGet, "/machines/"+url.PathEscape(machineID), nil, &result)
	return result, err
}

func (client *Client) put(ctx context.Context, endpoint string, payload any) (Response, error) {
	var result Response
	err := client.request(ctx, http.MethodPut, endpoint, payload, &result)
	return result, err
}

func (client *Client) request(ctx context.Context, method, endpoint string, payload, destination any) error {
	var encodedBody []byte
	var body io.Reader
	if payload != nil {
		encoded, err := json.Marshal(payload)
		if err != nil {
			return fmt.Errorf("encode request: %w", err)
		}
		if err := validateRequestBodySize(len(encoded)); err != nil {
			return err
		}
		encodedBody = encoded
		body = bytes.NewReader(encoded)
	}
	request, err := http.NewRequestWithContext(ctx, method, client.baseURL+endpoint+"?api-version=1.0", body)
	if err != nil {
		return fmt.Errorf("create request: %w", err)
	}
	request.Header.Set("Content-Type", "application/json")
	request.Header.Set("Accept", "application/json")
	if client.identity != nil && client.credential != "" {
		timestamp := fmt.Sprintf("%d", time.Now().Unix())
		nonce := uuid.NewString()
		digest := sha256.Sum256(encodedBody)
		bodyHash := fmt.Sprintf("%x", digest[:])
		canonicalPath := endpoint + "?api-version=1.0"
		canonical := strings.Join([]string{method, canonicalPath, timestamp, nonce, bodyHash}, "\n")
		signature, err := client.identity.Sign([]byte(canonical))
		if err != nil {
			return fmt.Errorf("sign agent request: %w", err)
		}
		request.Header.Set("X-Agent-Device-ID", client.deviceID)
		request.Header.Set("X-Agent-Credential", client.credential)
		request.Header.Set("X-Agent-Timestamp", timestamp)
		request.Header.Set("X-Agent-Nonce", nonce)
		request.Header.Set("X-Agent-Signature", signature)
	}
	response, err := client.http.Do(request)
	if err != nil {
		return fmt.Errorf("send request: %w", err)
	}
	defer response.Body.Close()
	if response.StatusCode < 200 || response.StatusCode >= 300 {
		return fmt.Errorf("agent API returned HTTP %d", response.StatusCode)
	}
	if err := json.NewDecoder(io.LimitReader(response.Body, 1<<20)).Decode(destination); err != nil {
		return fmt.Errorf("decode agent API response: %w", err)
	}
	var apiResponse *Response
	switch result := destination.(type) {
	case *Response:
		apiResponse = result
	case *DataResponse:
		apiResponse = &result.Response
	}
	if apiResponse != nil && apiResponse.Code != 0 {
		return &APIError{Code: apiResponse.Code, Message: apiResponse.Message}
	}
	return nil
}

func validateRequestBodySize(size int) error {
	if size > maxRequestBodyBytes {
		return &RequestBodyTooLargeError{Size: size, Limit: maxRequestBodyBytes}
	}
	return nil
}
