#Requires -Version 5.1
#Requires -RunAsAdministrator

[CmdletBinding()]
param(
    [string]$ConfigPath = 'C:\ProgramData\SamStarterAgent\config.json',
    [string]$DatabaseContainer = 'samstarter-local-check-database-1',
    [string]$DatabaseServer = 'tcp:127.0.0.1,14333',
    [string]$DatabaseName = 'SamStarter'
)

$ErrorActionPreference = 'Stop'
$serviceName = 'SamStarterAgent'
$tempPath = $null
$serviceStopped = $false
$password = $null

try {
    if (-not (Test-Path -LiteralPath $ConfigPath)) {
        throw "Agent config not found: $ConfigPath"
    }

    $config = Get-Content -Raw -LiteralPath $ConfigPath | ConvertFrom-Json
    $statePath = [string]$config.stateFile
    if (-not [System.IO.Path]::IsPathRooted($statePath) -or -not (Test-Path -LiteralPath $statePath)) {
        throw 'Agent state file is missing or not an absolute path.'
    }

    $apiUri = [Uri]$config.apiBaseUrl
    if ($apiUri.Host -notin @('localhost', '127.0.0.1', '::1')) {
        throw 'This repair script only permits a loopback Agent API endpoint.'
    }
    $readyUri = '{0}://{1}/readyz' -f $apiUri.Scheme, $apiUri.Authority
    $ready = Invoke-WebRequest -Uri $readyUri -Method Get -TimeoutSec 10 -UseBasicParsing
    if ([int]$ready.StatusCode -ne 200) {
        throw 'Local Agent API is not ready.'
    }

    $state = Get-Content -Raw -LiteralPath $statePath | ConvertFrom-Json
    if ($state.pending) {
        throw "Agent has pending operation '$($state.pending)'; reconcile that operation separately."
    }
    if ($null -eq $state.machine) {
        throw 'Agent state has no saved machine snapshot to reconcile.'
    }
    if ([Guid]::Parse([string]$state.companyId) -ne [Guid]::Parse([string]$config.companyId) -or $state.apiBaseUrl -ne $config.apiBaseUrl) {
        throw 'Agent state company or API endpoint does not match the config.'
    }
    if ([Guid]::Parse([string]$state.machine.companyUniqueId) -ne [Guid]::Parse([string]$config.companyId)) {
        throw 'Saved machine company does not match the configured company.'
    }

    $environment = @(docker inspect --format '{{range .Config.Env}}{{println .}}{{end}}' $DatabaseContainer | Where-Object { $_ -like 'MSSQL_SA_PASSWORD=*' })
    if ($LASTEXITCODE -ne 0 -or $environment.Count -ne 1) {
        throw 'Could not resolve the local database container password.'
    }
    $password = $environment[0].Substring('MSSQL_SA_PASSWORD='.Length)
    if ([string]::IsNullOrWhiteSpace($password)) {
        throw 'Local database container password is empty.'
    }

    $companyGuid = ([Guid]::Parse([string]$config.companyId)).ToString()
    $query = @"
SET NOCOUNT ON;
SELECT (
    SELECT CONVERT(varchar(36), m.UniqueId) AS MachineId,
           CONVERT(varchar(36), m.CompanyUniqueId) AS CompanyId,
           m.Name,
           p.ProcessorId AS CpuId,
           p.DeviceID AS CpuDeviceId,
           (SELECT COUNT(*) FROM dbo.NetworkAdapters n WHERE n.MachineId=m.Id) AS NetworkAdapterCount
    FROM dbo.Machines m
    LEFT JOIN dbo.Processors p ON p.Id=m.ProcessorId
    WHERE m.CompanyUniqueId='$companyGuid'
    FOR JSON PATH
) AS MachineRows;
"@
    $output = @(sqlcmd -S $DatabaseServer -U sa -P $password -C -d $DatabaseName -b -w 65535 -Q $query)
    $sqlResult = $LASTEXITCODE
    $password = $null
    if ($sqlResult -ne 0) {
        throw 'Could not read the local machine registration from SQL Server.'
    }

    $jsonLine = $output | Where-Object { $_.TrimStart().StartsWith('[') } | Select-Object -First 1
    if (-not $jsonLine) {
        throw 'SQL Server returned no machine rows for this company.'
    }
    $machines = @(ConvertFrom-Json -InputObject $jsonLine.Trim())
    if ($machines.Count -ne 1) {
        throw "Expected one machine row for this company; found $($machines.Count). No state changed."
    }
    $machine = $machines[0]
    if ([Guid]::Parse([string]$machine.CompanyId) -ne [Guid]::Parse([string]$config.companyId) -or
        [string]$state.machine.name -ne [string]$machine.Name -or
        [string]$state.machine.processor.processorId -ne [string]$machine.CpuId -or
        [string]$state.machine.processor.deviceID -ne [string]$machine.CpuDeviceId -or
        @($state.machine.networkAdapters).Count -ne [int]$machine.NetworkAdapterCount) {
        throw 'Saved inventory does not match the database machine. No state changed.'
    }

    $databaseGuid = ([Guid]::Parse([string]$machine.MachineId)).ToString()
    $savedGuid = ([Guid]::Parse([string]$state.machine.uniqueId)).ToString()
    if ($databaseGuid -eq $savedGuid) {
        Write-Host 'Saved machine GUID already matches SQL Server; no repair needed.'
        return
    }

    $service = Get-Service -Name $serviceName -ErrorAction Stop
    if ($service.Status -ne 'Stopped') {
        Stop-Service -Name $serviceName -Force
        $serviceStopped = $true
        $service.WaitForStatus([System.ServiceProcess.ServiceControllerStatus]::Stopped, [TimeSpan]::FromSeconds(30))
    }

    $backupPath = "$statePath.before-guid-repair-$(Get-Date -Format yyyyMMddHHmmss).bak"
    $tempPath = "$statePath.guid-repair.tmp"
    $state.machine.uniqueId = $databaseGuid
    $serialized = ConvertTo-Json -InputObject $state -Depth 100
    [System.IO.File]::WriteAllText($tempPath, $serialized, [System.Text.UTF8Encoding]::new($false))
    [System.IO.File]::Replace($tempPath, $statePath, $backupPath)
    $tempPath = $null

    Write-Host "Reconciled the saved machine GUID. State backup: $backupPath"
}
finally {
    if ($null -ne $password) { $password = $null }
    if ($tempPath -and (Test-Path -LiteralPath $tempPath)) {
        Remove-Item -LiteralPath $tempPath -Force -ErrorAction SilentlyContinue
    }
    if ($serviceStopped) {
        Start-Service -Name $serviceName
        (Get-Service -Name $serviceName).WaitForStatus([System.ServiceProcess.ServiceControllerStatus]::Running, [TimeSpan]::FromSeconds(30))
        Write-Host 'Agent service restarted.'
    }
}
