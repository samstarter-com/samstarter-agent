#Requires -Version 5.1
[CmdletBinding()] 
param([switch]$KeepData)

$ErrorActionPreference = "Stop"
$isAdministrator = ([Security.Principal.WindowsPrincipal][Security.Principal.WindowsIdentity]::GetCurrent()).IsInRole(
    [Security.Principal.WindowsBuiltInRole]::Administrator)
if (-not $isAdministrator) {
    $arguments = @("-NoProfile", "-ExecutionPolicy", "Bypass", "-File", ('"{0}"' -f $MyInvocation.MyCommand.Path))
    if ($KeepData) { $arguments += "-KeepData" }
    Start-Process -FilePath "powershell.exe" -ArgumentList $arguments -Verb RunAs -Wait
    exit $LASTEXITCODE
}

$installFolder = Join-Path $env:ProgramFiles "SamStarterAgent"
$installedExe = Join-Path $installFolder "samstarter-agent.exe"
$configPath = Join-Path $env:ProgramData "SamStarterAgent\config.json"

if (Test-Path $installedExe) {
    $arguments = @("-uninstall", "-config", $configPath)
    if (-not $KeepData) { $arguments += "-remove-data" }
    & $installedExe @arguments
    if ($LASTEXITCODE -ne 0) { throw "Agent uninstall failed with exit code $LASTEXITCODE." }
}
else {
    $service = Get-Service -Name "SamStarterAgent" -ErrorAction SilentlyContinue
    if ($service) {
        Stop-Service -Name "SamStarterAgent" -Force -ErrorAction SilentlyContinue
        & sc.exe delete "SamStarterAgent"
        if ($LASTEXITCODE -ne 0) { throw "Failed to delete SamStarterAgent." }
    }
}

if (-not $KeepData) {
    Remove-Item -LiteralPath (Join-Path $env:ProgramData "SamStarterAgent") -Recurse -Force -ErrorAction SilentlyContinue
}
Remove-Item -LiteralPath $installFolder -Recurse -Force -ErrorAction SilentlyContinue
Write-Host "Removed SamStarterAgent."
