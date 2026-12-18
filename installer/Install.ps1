#Requires -Version 5.1
[CmdletBinding()]
param(
    [Parameter(Mandatory = $false)]
    [string]$EnrollmentCode,

    [Parameter(Mandatory = $false)]
    [string]$ApiUrl,

    [switch]$AllowHttp,

    [Parameter(Mandatory = $false)]
    [string]$ExePath
)

$ErrorActionPreference = "Stop"
$isAdministrator = ([Security.Principal.WindowsPrincipal][Security.Principal.WindowsIdentity]::GetCurrent()).IsInRole(
    [Security.Principal.WindowsBuiltInRole]::Administrator)
if (-not $isAdministrator) {
    $arguments = @("-NoProfile", "-ExecutionPolicy", "Bypass", "-File", ('"{0}"' -f $MyInvocation.MyCommand.Path))
    if ($EnrollmentCode) { $arguments += @("-EnrollmentCode", ('"{0}"' -f $EnrollmentCode)) }
    if ($ApiUrl) { $arguments += @("-ApiUrl", ('"{0}"' -f $ApiUrl)) }
    if ($AllowHttp) { $arguments += "-AllowHttp" }
    if ($ExePath) { $arguments += @("-ExePath", ('"{0}"' -f $ExePath)) }
    Start-Process -FilePath "powershell.exe" -ArgumentList $arguments -Verb RunAs -Wait
    exit $LASTEXITCODE
}

if (-not $EnrollmentCode) {
    $EnrollmentCode = Read-Host "Agent enrollment code"
}
if ([string]::IsNullOrWhiteSpace($EnrollmentCode)) {
    throw "EnrollmentCode is required."
}

if (-not $ApiUrl) {
    $ApiUrl = Read-Host "Agent API base URL (for example https://samstarter.example/agent/api)"
}
$apiUri = [Uri]$ApiUrl
if ($apiUri.Scheme -ne "https" -and $apiUri.Scheme -ne "http") {
    throw "ApiUrl must use HTTP or HTTPS."
}
if ($apiUri.Scheme -eq "http" -and -not $AllowHttp) {
    throw "Plain HTTP requires -AllowHttp."
}

if (-not $ExePath) {
    $defaultExe = Join-Path (Split-Path -Parent $PSScriptRoot) "dist\samstarter-agent.exe"
    if (Test-Path $defaultExe) {
        $ExePath = $defaultExe
    }
    else {
        throw "Build the agent first or pass -ExePath."
    }
}

$installFolder = Join-Path $env:ProgramFiles "SamStarterAgent"
New-Item -ItemType Directory -Force -Path $installFolder | Out-Null
$installedExe = Join-Path $installFolder "samstarter-agent.exe"
Copy-Item -LiteralPath $ExePath -Destination $installedExe -Force

$configPath = Join-Path $env:ProgramData "SamStarterAgent\config.json"
$arguments = @(
    "-install",
    "-config", $configPath,
    "-api-url", $apiUri.AbsoluteUri.TrimEnd("/"),
    "-enrollment-code", $EnrollmentCode
)
if ($AllowHttp) { $arguments += "-allow-http" }

& $installedExe @arguments
if ($LASTEXITCODE -ne 0) { throw "Agent installation failed with exit code $LASTEXITCODE." }

$service = Get-Service -Name "SamStarterAgent" -ErrorAction Stop
if ($service.Status -ne "Running") {
    Start-Service -Name "SamStarterAgent"
    $service.WaitForStatus([System.ServiceProcess.ServiceControllerStatus]::Running, [TimeSpan]::FromSeconds(30))
}

Write-Host "Installed SamStarterAgent and verified service state: $($service.Status)"
