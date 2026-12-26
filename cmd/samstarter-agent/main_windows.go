package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"log"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strings"
	"time"

	"samstarter-agent/internal/agent"
	"samstarter-agent/internal/agentapi"
	"samstarter-agent/internal/agentidentity"
	"samstarter-agent/internal/processwatch"
	"samstarter-agent/internal/wincollector"

	"github.com/google/uuid"
	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/svc"
)

type config struct {
	APIBaseURL     string `json:"apiBaseUrl"`
	CompanyID      string `json:"companyId,omitempty"`
	StateFile      string `json:"stateFile"`
	AllowHTTP      bool   `json:"allowHttp"`
	EnrollmentCode string `json:"enrollmentCode,omitempty"`
	IdentityFile   string `json:"identityFile,omitempty"`
}

func loadConfig(path string) (config, error) {
	var settings config
	file, err := os.Open(path)
	if err != nil {
		return settings, err
	}
	defer file.Close()
	decoder := json.NewDecoder(io.LimitReader(file, 64*1024))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&settings); err != nil {
		return settings, err
	}
	settings.APIBaseURL = strings.TrimRight(settings.APIBaseURL, "/")
	if _, err := agentapi.New(settings.APIBaseURL); err != nil {
		return settings, err
	}
	if !strings.HasPrefix(strings.ToLower(settings.APIBaseURL), "https://") && !settings.AllowHTTP {
		return settings, errors.New("HTTP requires allowHttp=true")
	}
	if !filepath.IsAbs(settings.StateFile) {
		return settings, errors.New("stateFile must be an absolute path")
	}
	if settings.IdentityFile == "" {
		settings.IdentityFile = filepath.Join(filepath.Dir(settings.StateFile), "agent.key")
	}
	if !filepath.IsAbs(settings.IdentityFile) {
		return settings, errors.New("identityFile must be an absolute path")
	}
	return settings, nil
}

func lockState(path string) (*os.File, error) {
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		return nil, err
	}
	file, err := os.OpenFile(path+".lock", os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		return nil, err
	}
	var overlapped windows.Overlapped
	if err := windows.LockFileEx(windows.Handle(file.Fd()), windows.LOCKFILE_EXCLUSIVE_LOCK|windows.LOCKFILE_FAIL_IMMEDIATELY, 0, 1, 0, &overlapped); err != nil {
		file.Close()
		return nil, fmt.Errorf("state is already in use: %w", err)
	}
	return file, nil
}

func run(ctx context.Context, cycle *agent.Cycle) {
	for {
		log.Print("collection cycle starting")
		interval, err := cycle.Run(ctx)
		if err != nil {
			log.Printf("collection failed: %v", err)
		} else {
			log.Printf("collection cycle completed; next interval %s", interval)
		}
		if interval < 5*time.Second || interval > time.Hour {
			interval = agent.DefaultInterval
		}
		timer := time.NewTimer(interval)
		select {
		case <-ctx.Done():
			timer.Stop()
			return
		case <-timer.C:
		}
	}
}

type service struct {
	cycle   *agent.Cycle
	prepare func(context.Context) error
}

func (service *service) Execute(_ []string, changes <-chan svc.ChangeRequest, statuses chan<- svc.Status) (bool, uint32) {
	log.Print("Windows service execute started")
	statuses <- svc.Status{State: svc.StartPending}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		defer close(done)
		if service.prepare != nil {
			if err := service.prepare(ctx); err != nil {
				log.Printf("agent preparation failed: %v", err)
				return
			}
		}
		run(ctx, service.cycle)
	}()
	statuses <- svc.Status{State: svc.Running, Accepts: svc.AcceptStop | svc.AcceptShutdown}
	for change := range changes {
		switch change.Cmd {
		case svc.Interrogate:
			statuses <- change.CurrentStatus
		case svc.Stop, svc.Shutdown:
			statuses <- svc.Status{State: svc.StopPending}
			cancel()
			<-done
			return false, 0
		}
	}
	cancel()
	<-done
	return false, 0
}

const defaultServiceName = "SamStarterAgent"

func writeInstallerConfig(path, apiURL, enrollmentCode string, allowHTTP bool) error {
	if _, err := agentapi.New(apiURL); err != nil {
		return err
	}
	if strings.HasPrefix(strings.ToLower(apiURL), "http://") && !allowHTTP {
		return errors.New("HTTP requires -allow-http")
	}
	settings := config{APIBaseURL: strings.TrimRight(apiURL, "/"), StateFile: filepath.Join(filepath.Dir(path), "state.json"), IdentityFile: filepath.Join(filepath.Dir(path), "agent.key"), EnrollmentCode: strings.TrimSpace(enrollmentCode), AllowHTTP: allowHTTP}
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		return err
	}
	legacyDataDirectory := filepath.Join(filepath.Dir(filepath.Dir(path)), "SamStarterGo")
	for _, name := range []string{"state.json", "agent.key"} {
		legacyPath := filepath.Join(legacyDataDirectory, name)
		newPath := filepath.Join(filepath.Dir(path), name)
		if _, err := os.Stat(newPath); err == nil {
			continue
		}
		data, err := os.ReadFile(legacyPath)
		if err != nil {
			if errors.Is(err, os.ErrNotExist) {
				continue
			}
			return fmt.Errorf("read legacy agent %s: %w", name, err)
		}
		if err := os.WriteFile(newPath, data, 0600); err != nil {
			return fmt.Errorf("migrate legacy agent %s: %w", name, err)
		}
	}
	data, err := json.MarshalIndent(settings, "", "  ")
	if err != nil {
		return err
	}
	data = append(data, '\n')
	if err := os.WriteFile(path, data, 0600); err != nil {
		return err
	}
	return nil
}

func runSC(args ...string) error {
	command := exec.Command("sc.exe", args...)
	output, err := command.CombinedOutput()
	if err != nil {
		return fmt.Errorf("sc.exe %s failed: %w: %s", strings.Join(args, " "), err, strings.TrimSpace(string(output)))
	}
	return nil
}

func installService(executable, configPath string) error {
	_ = runSC("stop", defaultServiceName)
	for attempt := 0; attempt < 20; attempt++ {
		if err := runSC("query", defaultServiceName); err != nil {
			break
		}
		time.Sleep(100 * time.Millisecond)
	}
	_ = runSC("delete", defaultServiceName)
	for attempt := 0; attempt < 20; attempt++ {
		if err := runSC("query", defaultServiceName); err != nil {
			break
		}
		time.Sleep(100 * time.Millisecond)
	}
	binaryPath := fmt.Sprintf(`"%s" -config "%s"`, executable, configPath)
	if err := runSC("create", defaultServiceName, "binPath=", binaryPath, "start=", "delayed-auto", "obj=", "LocalSystem", "depend=", "winmgmt"); err != nil {
		return err
	}
	if err := runSC("description", defaultServiceName, "description=SamStarter Go Windows inventory agent"); err != nil {
		return err
	}
	if err := runSC("failure", defaultServiceName, "reset=", "86400", "actions=", "restart/5000/restart/5000/restart/30000"); err != nil {
		return err
	}
	return runSC("start", defaultServiceName)
}

func uninstallService(removeData bool, configPath string) error {
	_ = runSC("stop", defaultServiceName)
	if err := runSC("delete", defaultServiceName); err != nil {
		return err
	}
	if removeData {
		if err := os.RemoveAll(filepath.Dir(configPath)); err != nil {
			return err
		}
	}
	return nil
}

func main() {
	configPath := flag.String("config", "", "absolute path to the agent configuration")
	install := flag.Bool("install", false, "install and start the Windows service")
	prepareConfig := flag.Bool("prepare-config", false, "write protected configuration without installing or starting the service")
	uninstall := flag.Bool("uninstall", false, "uninstall the Windows service")
	removeData := flag.Bool("remove-data", false, "remove the agent state and log during uninstall")
	adoptMachineID := flag.String("adopt-machine-id", "", "adopt an existing machine GUID instead of registering a new machine")
	reconcilePending := flag.Bool("reconcile-pending", false, "automatically reconcile an uncertain machine registration when it is reachable")
	apiURL := flag.String("api-url", "", "Agent API base URL")
	allowHTTP := flag.Bool("allow-http", false, "explicitly permit plaintext HTTP")
	enrollmentCode := flag.String("enrollment-code", "", "single-use agent enrollment code")
	flag.Parse()

	if *prepareConfig {
		path := *configPath
		if path == "" {
			path = filepath.Join(`C:\ProgramData`, "SamStarterAgent", "config.json")
		}
		if *apiURL == "" || *enrollmentCode == "" {
			log.Fatal("-prepare-config requires -api-url and -enrollment-code")
		}
		if err := writeInstallerConfig(path, *apiURL, *enrollmentCode, *allowHTTP); err != nil {
			log.Fatal(err)
		}
		return
	}
	if *uninstall {
		path := *configPath
		if path == "" {
			path = filepath.Join(`C:\ProgramData`, "SamStarterAgent", "config.json")
		}
		if err := uninstallService(*removeData, path); err != nil {
			log.Fatal(err)
		}
		return
	}
	if *install {
		path := *configPath
		if path == "" {
			path = filepath.Join(`C:\ProgramData`, "SamStarterAgent", "config.json")
		}
		if *apiURL == "" || *enrollmentCode == "" {
			log.Fatal("-install requires -api-url and -enrollment-code")
		}
		if err := writeInstallerConfig(path, *apiURL, *enrollmentCode, *allowHTTP); err != nil {
			log.Fatal(err)
		}
		executable, err := os.Executable()
		if err != nil {
			log.Fatal(err)
		}
		if err := installService(executable, path); err != nil {
			log.Fatal(err)
		}
		return
	}
	if *configPath == "" {
		log.Fatal("-config must specify an absolute path")
	}
	settings, err := loadConfig(*configPath)
	if err != nil {
		log.Fatalf("configuration: %v", err)
	}
	lock, err := lockState(settings.StateFile)
	if err != nil {
		log.Fatalf("lock state: %v", err)
	}
	defer lock.Close()
	client, err := agentapi.New(settings.APIBaseURL)
	if err != nil {
		log.Fatal(err)
	}
	identity, err := agentidentity.LoadOrCreate(settings.IdentityFile)
	if err != nil {
		log.Fatalf("agent identity: %v", err)
	}
	store := agent.FileStore{Path: settings.StateFile}
	adoptedMachineID := strings.TrimSpace(*adoptMachineID)
	if adoptedMachineID != "" {
		id, err := uuid.Parse(adoptedMachineID)
		if err != nil || id == uuid.Nil {
			log.Fatal("-adopt-machine-id must be a non-empty GUID")
		}
		adoptedMachineID = id.String()
	}
	cycle := &agent.Cycle{APIBaseURL: settings.APIBaseURL, Collector: wincollector.WindowsCollector{}, API: client, Store: store, ProcessMonitor: processwatch.WindowsMonitor{}, AdoptMachineID: adoptedMachineID, ReconcilePending: *reconcilePending}
	prepare := func(ctx context.Context) error {
		state, err := store.Load()
		if err != nil {
			return fmt.Errorf("load agent state: %w", err)
		}
		adoptionNeedsEnrollment := adoptedMachineID != "" && state.DeviceID != adoptedMachineID
		if state.AgentCredential == "" || state.CredentialExpiresAt.Before(time.Now().Add(5*time.Minute)) || adoptionNeedsEnrollment {
			if strings.TrimSpace(settings.EnrollmentCode) == "" {
				return errors.New("a current enrollment code is required; generate one in Administration")
			}
			machineID := adoptedMachineID
			if machineID == "" {
				if state.Machine != nil {
					machineID = state.Machine.UniqueID
				}
				if state.DeviceID != "" {
					machineID = state.DeviceID
				}
			}
			enrollment, err := client.Enroll(ctx, agentapi.EnrollmentRequest{
				EnrollmentCode:  settings.EnrollmentCode,
				MachineUniqueID: machineID,
				PublicKey:       identity.PublicKeyBase64(),
			})
			if err != nil {
				return fmt.Errorf("agent enrollment: %w", err)
			}
			if enrollment.CompanyUniqueID == "" {
				return errors.New("agent enrollment did not return a company ID")
			}
			state.CompanyID = enrollment.CompanyUniqueID
			state.DeviceID = enrollment.MachineUniqueID
			state.AgentCredential = enrollment.Credential
			state.CredentialExpiresAt = enrollment.CredentialExpiresAt
			if err := store.Save(state); err != nil {
				return fmt.Errorf("save agent credential: %w", err)
			}
		}
		if state.CompanyID == "" {
			return errors.New("agent state does not contain a company ID; rerun enrollment")
		}
		cycle.CompanyID = state.CompanyID
		client.SetAgentIdentity(identity, state.DeviceID, state.AgentCredential)
		return nil
	}
	isService, err := svc.IsWindowsService()
	if err != nil {
		log.Fatal(err)
	}
	if isService {
		logPath := settings.StateFile + ".log"
		if info, err := os.Stat(logPath); err == nil && info.Size() >= 5*1024*1024 {
			_ = os.Remove(logPath + ".1")
			_ = os.Rename(logPath, logPath+".1")
		}
		logFile, err := os.OpenFile(logPath, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0600)
		if err != nil {
			log.Fatal(err)
		}
		defer logFile.Close()
		log.SetOutput(logFile)
		if err := svc.Run("SamStarterAgent", &service{cycle: cycle, prepare: prepare}); err != nil {
			log.Fatal(err)
		}
		return
	}
	if err := prepare(context.Background()); err != nil {
		log.Fatal(err)
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	run(ctx, cycle)
}
