# SamStarter Agent

This is a Windows-native, partial replacement for the .NET Framework agent. It builds without .NET. It is not yet a drop-in replacement: do not deploy it as a production replacement until the limitations below are addressed and it has been tested against a disposable Agent API/database.

## What it does

- Registers a machine and sends machine-wide software inventory, OS details, operation mode and the interactive user reported by WMI.
- Reads machine settings and sends periodic heartbeats. Polling defaults to one hour; a server interval is accepted only between 5,000 and 3,600,000 milliseconds.
- Collects software from machine-wide and per-user uninstall registry views, and legacy-compatible machine, processor, network, OS and operation-mode properties from WMI and Windows APIs.
- Monitors server-configured watched processes and reports start/stop transitions to the Agent API.
- Enrolls with a 15-minute, single-use enrollment code, stores an Ed25519 private key outside the JSON configuration, and signs every inventory request with a timestamp and nonce.
- Runs either in the foreground or as a Windows service named `SamStarterAgent`. Only one process can use a particular state file at a time.
- Sends no environment-variable values. Other collected information is sensitive: it includes machine/user names, software, MAC addresses, processor IDs and OS serial number. Inventory is sent to the configured endpoint.

## Requirements and build

Go 1.27 or newer is required to build. From this directory on Windows:

```powershell
go test ./...
go build -o samstarter-agent.exe ./cmd/samstarter-agent
```

The executable is Windows-only. WMI and registry access must be available to its service account. Tests use synthetic data and mocked HTTP; they do not invoke the collector.

## Installer

A Windows MSI and an elevated PowerShell installer are provided. They install `samstarter-agent.exe` and its Windows service as `SamStarterAgent`, write the protected configuration, and start the service under `LocalSystem`.

Build the executable and MSI from an elevated Windows PowerShell:

```powershell
& .\installer\Build.ps1
```

The MSI is written to `dist\SamStarterAgent.msi`. In an interactive install, its wizard asks only for a short-lived enrollment code. The company GUID is returned by the Agent API after enrollment. Generate the code in Administration > Summary > Agent enrollment. The MSI defaults to the legacy Agent API URL `https://samstarter.com/agent/api`.

## Publish the repository

Install GitHub CLI and authenticate with an account that can create repositories in the `samstarter-com` organization. From this directory, run:

```powershell
.\publish.ps1
```

The script creates `samstarter-com/samstarter-agent` as a private repository if it does not exist, verifies that the working tree is clean, and pushes the current `main` branch without force. To create a public repository instead, pass the `-Visibility Public` parameter.

For an unattended install, provide `ENROLLMENTCODE`; the built-in API URL is used unless `APIURL` is explicitly overridden:

```powershell
msiexec.exe /i .\dist\SamStarterAgent.msi /qn `
  ENROLLMENTCODE=<single-use-code>
```

Local disposable HTTP testing requires the explicit property:

```powershell
msiexec.exe /i .\dist\SamStarterAgent.msi /qn `
  ENROLLMENTCODE=<single-use-code> `
  APIURL=http://localhost:18081/agent/api `
  ALLOWHTTP=1
```

The agent validates the enrollment code and API URL before service registration. The MSI validates the API URL locally and the agent exchanges the enrollment code for a machine credential before its first inventory cycle. The MSI service starts immediately, so install against production only when that inventory submission is intended and approved.

For an interactive elevated installation, run:

```powershell
& .\installer\Install.ps1
```

It prompts for the enrollment code and API URL. Use `-AllowHttp` only for explicit local HTTP testing. Complete uninstall removes service, executable, configuration, state and log:

```powershell
& .\installer\Uninstall.ps1
```

After uninstall, verify with `Get-Service SamStarterAgent`; it should not be returned. MSI uninstall is supported with `/x .\dist\SamStarterAgent.msi /qn`.

## Configuration

Create a JSON configuration in a directory restricted to administrators and the service account. Set `enrollmentCode` to the current single-use code and choose the Agent API deliberately. The agent executable has no built-in URL; only the MSI defaults to the legacy production endpoint. For local, disposable testing only, an example is:

```json
{
  "apiBaseUrl": "http://localhost:18081/agent/api",
  "enrollmentCode": "REPLACE-WITH-SINGLE-USE-CODE",
  "stateFile": "C:\\ProgramData\\SamStarterAgent\\state.json",
  "allowHttp": true
}
```

Omit `allowHttp` for HTTPS. Plain HTTP is permitted only with explicit opt-in and exposes inventory in transit. URLs with credentials and HTTP redirects are rejected. Set a Windows ACL on the state directory and configuration so only administrators and the service identity can read or write them: Go's Unix-style file modes do not establish Windows ACLs. The state file contains inventory snapshots, company and machine IDs, and the API URL; its adjacent `.log` file contains service errors. State is separate from the legacy agent. Back it up securely and do not share it between endpoints or companies.

Once explicitly configured, foreground execution is:

```powershell
.\samstarter-agent.exe -config C:\ProgramData\SamStarterAgent\config.json
```

This immediately collects and sends real inventory. Stop with Ctrl+C. The MSI installs and manages the `SamStarterAgent` Windows service. Do not run this alongside the legacy service against the same machine and company: it would register a separate machine.

## Recovery after a failed update

The API can commit a request before the response is lost, and software requests can partially succeed. To avoid silently duplicating inventory, the agent writes a `pending` operation before each inventory mutation and stops subsequent collection cycles if the outcome is uncertain, including when a server returns an error. Inspect the error log and compare the affected machine, software, OS, operation mode or user records with the server. Reconcile the server records and local snapshot before clearing `pending` in the protected state file. Do not simply delete the state file or clear the marker: doing so can register duplicate machines or duplicate software history. If machine registration succeeded but its response was lost, obtain the machine GUID from the server and reconstruct the corresponding local machine snapshot before clearing the marker. Manual recovery is not automated.

For a local Agent API database where the machine row exists but the saved machine GUID differs, run `tools\Repair-LocalMachineGuid.ps1` from an elevated PowerShell. It verifies a loopback API, SQL readiness, and matching company/machine snapshot fields, backs up the state file, updates only the saved GUID, then restarts the service. This triggers another collection cycle and sends real inventory to the configured endpoint. It is intended only for the local Compose database and does not resolve other pending operations.

The Agent API rejects request bodies larger than 4 MiB. The agent checks this limit before sending; a locally rejected request cannot have changed server state, so its pending marker is cleared and the operation can be retried after correcting the payload.

## Known gaps

- Live WMI process/event and Windows Service Control Manager behavior still requires validation on a real Windows workstation.
- Short-lived processes can be missed by polling-based process snapshots when they start and stop between collection cycles.
- Adopting an existing machine requires `-adopt-machine-id`; the agent enrolls its credential for that GUID, and the server-side machine must be enabled and belong to the enrollment code's company.
- Automatic reconciliation only confirms uncertain machine registration with a heartbeat. Software and other partially completed operations remain intentionally blocked until they are manually reconciled.
- Synchronous WMI collection can delay service shutdown if Windows does not return promptly.
