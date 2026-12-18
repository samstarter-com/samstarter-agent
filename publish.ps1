#Requires -Version 5.1
[CmdletBinding()]
param(
    [ValidateSet("Private", "Public")]
    [string]$Visibility = "Private",
    [string]$Organization = "samstarter-com",
    [string]$Repository = "samstarter-agent",
    [string]$Branch = "main"
)

$ErrorActionPreference = "Stop"
$projectRoot = Split-Path -Parent $MyInvocation.MyCommand.Path

if (-not (Get-Command git -ErrorAction SilentlyContinue)) {
    throw "Git is required. Install Git for Windows and run this script again."
}
if (-not (Get-Command gh -ErrorAction SilentlyContinue)) {
    throw "GitHub CLI is required. Install gh, run 'gh auth login', then retry."
}

& gh auth status 1>$null
if ($LASTEXITCODE -ne 0) {
    throw "GitHub CLI is not authenticated. Run 'gh auth login' with an account that can create repositories in $Organization."
}

$gitRoot = (& git -C $projectRoot rev-parse --show-toplevel 2>$null)
if ($LASTEXITCODE -ne 0 -or -not $gitRoot) {
    throw "The project directory is not a Git repository."
}
$gitRoot = $gitRoot.Trim()

$branchName = (& git -C $gitRoot branch --show-current).Trim()
if ($LASTEXITCODE -ne 0) {
    throw "Could not determine the current Git branch."
}
if ($branchName -ne $Branch) {
    throw "Current branch is '$branchName'; expected '$Branch'. Switch branches before publishing."
}

$status = (& git -C $gitRoot status --porcelain)
if ($LASTEXITCODE -ne 0) {
    throw "Could not inspect the Git working tree."
}
if ($status) {
    throw "The working tree has uncommitted changes. Commit or stash them before publishing."
}

$repositoryPath = "$Organization/$Repository"
$repoLookup = & gh api "repos/$repositoryPath" 2>&1
$repoLookupExit = $LASTEXITCODE
if ($repoLookupExit -ne 0) {
    $lookupText = $repoLookup -join "`n"
    if ($lookupText -notmatch '404|Not Found') {
        throw "Could not access $repositoryPath. Check organization access. GitHub response: $lookupText"
    }

    $privateValue = if ($Visibility -eq "Private") { "true" } else { "false" }
    & gh api --method POST "orgs/$Organization/repos" -f "name=$Repository" -F "private=$privateValue" 1>$null
    if ($LASTEXITCODE -ne 0) {
        throw "Could not create $repositoryPath. Confirm you have permission to create repositories in the organization."
    }
    Write-Host "Created $repositoryPath ($Visibility)."
}
else {
    Write-Host "Using existing repository $repositoryPath."
}

$expectedRemote = "https://github.com/$repositoryPath.git"
$remote = & git -C $gitRoot remote get-url origin 2>$null
if ($LASTEXITCODE -eq 0) {
    $normalizedRemote = $remote.Trim().TrimEnd('/') -replace '\.git$', ''
    if ($normalizedRemote -match '^git@github\.com:(.+)$') {
        $normalizedRemote = "https://github.com/$($Matches[1])"
    }
    $normalizedExpected = $expectedRemote -replace '\.git$', ''
    if ($normalizedRemote -ne $normalizedExpected) {
        throw "The existing origin is '$remote', not '$expectedRemote'. Refusing to push to a different repository."
    }
}
else {
    & git -C $gitRoot remote add origin $expectedRemote
    if ($LASTEXITCODE -ne 0) {
        throw "Could not configure the origin remote."
    }
}

& git -C $gitRoot push --set-upstream origin $Branch
if ($LASTEXITCODE -ne 0) {
    throw "Push failed. If the remote repository is non-empty, fetch and integrate its commits, then rerun this script. No force push was attempted."
}

Write-Host "Published $repositoryPath branch '$Branch'."
