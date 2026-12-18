param(
    [ValidateSet("Debug", "Release")]
    [string]$Configuration = "Release"
)

$ErrorActionPreference = "Stop"
$projectRoot = Split-Path -Parent $PSScriptRoot
$dist = Join-Path $projectRoot "dist"
New-Item -ItemType Directory -Force -Path $dist | Out-Null

Push-Location $projectRoot
try {
    $env:GOOS = "windows"
    $env:GOARCH = "amd64"
    $exe = Join-Path $dist "samstarter-agent.exe"
    & go build -o $exe ./cmd/samstarter-agent
    if ($LASTEXITCODE -ne 0) { throw "Go build failed with exit code $LASTEXITCODE." }

    & dotnet build (Join-Path $PSScriptRoot "SamStarterAgent.wixproj") `
        -c $Configuration `
        -p:AgentExe=$exe `
        -o $dist
    if ($LASTEXITCODE -ne 0) { throw "WiX build failed with exit code $LASTEXITCODE." }

    Get-ChildItem $dist -Filter "SamStarterAgent.msi" |
        Select-Object FullName, Length, LastWriteTime
}
finally {
    Remove-Item Env:GOOS -ErrorAction SilentlyContinue
    Remove-Item Env:GOARCH -ErrorAction SilentlyContinue
    Pop-Location
}
