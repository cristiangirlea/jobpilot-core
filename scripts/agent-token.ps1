<#
.SYNOPSIS
Mint a JobPilot agent token from the terminal, for the MCP server or a script.

.DESCRIPTION
Agent tokens are normally created under Settings in the web app. This does
the same from a shell: it asks for your email and password, logs in to get a
short-lived session token, uses it to mint a long-lived agent token, and
prints that token once together with the command that registers the MCP
server with Claude Code: ready to run when the server is built in this
checkout and its path is plain text in any shell, otherwise a template to
fill in.

The password is read as a secure string and sent only to the JobPilot API you
point this at. It is never printed, stored, or written to history. The agent
token is printed once and cannot be shown again, exactly as in the web app.

.EXAMPLE
pwsh -File scripts/agent-token.ps1 -Name "Claude Code on this laptop" -Write

.EXAMPLE
pwsh -File scripts/agent-token.ps1 -Api http://localhost:8080 -ExpiresInDays 90
#>
param(
    [string]$Name = "Claude Code on $env:COMPUTERNAME",
    # Grant write as well as read. Without it the token can look but not act.
    [switch]$Write,
    [ValidateRange(0, 365)][int]$ExpiresInDays = 0,
    [string]$Api = $(if ($env:JOBPILOT_API_URL) { $env:JOBPILOT_API_URL } else { "http://localhost:8080" }),
    # For automation only. Interactive use should let the prompt ask.
    [System.Management.Automation.PSCredential]$Credential
)
$ErrorActionPreference = "Stop"
$Api = $Api.TrimEnd("/")
if ($Api.EndsWith("/api")) { $Api = $Api.Substring(0, $Api.Length - 4) }

if (-not $Credential) {
    $email = Read-Host "JobPilot email"
    $secret = Read-Host "Password" -AsSecureString
    $Credential = New-Object System.Management.Automation.PSCredential($email, $secret)
}

function Invoke-JobPilot {
    param([string]$Method, [string]$Path, $Body, [string]$Token)
    $arguments = @{ Method = $Method; Uri = "$Api/api$Path"; ContentType = "application/json" }
    if ($Token) { $arguments.Headers = @{ Authorization = "Bearer $Token" } }
    if ($null -ne $Body) { $arguments.Body = ($Body | ConvertTo-Json -Depth 5) }
    try { Invoke-RestMethod @arguments }
    catch {
        $detail = $_.ErrorDetails.Message
        if ($detail) { try { $detail = ($detail | ConvertFrom-Json).error } catch {} }
        if (-not $detail) { $detail = $_.Exception.Message }
        throw "JobPilot API ($Method $Path): $detail"
    }
}

# The session token lives only in this variable for the next two calls.
$login = Invoke-JobPilot POST "/auth/login" @{
    email    = $Credential.UserName
    password = $Credential.GetNetworkCredential().Password
}
# The outer @() keeps a single scope a list in the JSON.
$scopes = @(if ($Write) { "read"; "write" } else { "read" })
$created = Invoke-JobPilot POST "/tokens" @{ name = $Name; scopes = $scopes; expires_in_days = $ExpiresInDays } $login.token

$binary = [IO.Path]::GetFullPath((Join-Path (Split-Path $PSScriptRoot -Parent) "apps/mcp/jobpilot-mcp"))
if ($IsWindows -or $env:OS -eq "Windows_NT") { $binary += ".exe" }
$access = if ($Write) { "read and write" } else { "read only" }
$expiry = if ($ExpiresInDays -gt 0) { "expires in $ExpiresInDays days" } else { "never expires; revoke it under Settings when done" }

Write-Host ""
Write-Host "Agent token '$Name' ($access, $expiry). It will not be shown again:" -ForegroundColor Yellow
Write-Output $created.token
Write-Host ""
# The template ends in a placeholder, so a shell refuses it until it is filled
# in. It is also what a path or an address gets that some shell would read as
# more than text.
$built = Test-Path -LiteralPath $binary -PathType Leaf
$plainApi = $Api -match '^[\w.:/-]+$'
if ($built -and $plainApi -and $binary -match '^[\w .:/\\~-]+$') {
    Write-Host "For your first connector in Claude Code, run:"
    Write-Host "  claude mcp add --scope user jobpilot -e JOBPILOT_TOKEN=$($created.token) -e JOBPILOT_API_URL=$Api -- `"$binary`""
} else {
    if ($built) { Write-Host "The server is built at: $binary" } else { Write-Host "Build the MCP server first, with 'make mcp'." }
    if (-not $plainApi) { Write-Host "The API address is: $Api" }
    $shownApi = if ($plainApi) { $Api } else { "<API address>" }
    Write-Host "For your first connector in Claude Code, fill in the parts in angle brackets, quoted as your shell needs:"
    Write-Host "  claude mcp add --scope user jobpilot -e JOBPILOT_TOKEN=<token> -e JOBPILOT_API_URL=$shownApi -- <path to jobpilot-mcp>"
}
Write-Host "With a jobpilot connector already registered, replace the token in it instead."
Write-Host "A script needs no connector: save the token to a file and name that file in JOBPILOT_TOKEN_FILE."
