<#
.SYNOPSIS
Tests what scripts/agent-token.ps1 sends and prints, against stand-ins for the
API and for the checkout it is in. It writes no file.
#>
$ErrorActionPreference = "Stop"
$password = New-Object System.Security.SecureString
"invented".ToCharArray() | ForEach-Object { $password.AppendChar($_) }
$login = New-Object System.Management.Automation.PSCredential("someone@example.test", $password)

# The script's own text, told which checkout it is in.
$text = Get-Content -Raw -LiteralPath (Join-Path $PSScriptRoot "agent-token.ps1")
if ($text.Split([string[]]'$PSScriptRoot', "None").Count -ne 2) { throw "agent-token-test: the script names its folder once" }
$script = [scriptblock]::Create($text.Replace('$PSScriptRoot', '$testFolder'))

# A function is found before the cmdlet of the same name.
$asked = @{}
function Invoke-RestMethod {
    param($Method, $Uri, $ContentType, $Headers, $Body)
    if ("$Method $Uri" -ceq "POST $address/api/auth/login") { return [pscustomobject]@{ token = "session" } }
    if ("$Method $Uri" -cne "POST $address/api/tokens" -or $Headers.Authorization -cne "Bearer session") { throw "unexpected request: $Method $Uri" }
    $asked.Body = $Body
    [pscustomobject]@{ token = "jpat_example" }
}
function Test-Path {
    param($LiteralPath, $PathType)
    if ($LiteralPath -cne $server -or $PathType -cne "Leaf") { throw "unexpected path: $LiteralPath $PathType" }
    $built
}
# What the script prints in a checkout of this name, with the server built or not.
function Get-Printed {
    param([string]$checkout, [switch]$built, [switch]$Write, [string]$address = "http://api.example.test")
    $root = [IO.Path]::Combine([IO.Path]::GetPathRoot($PSScriptRoot), "somewhere", $checkout)
    $testFolder = Join-Path $root "scripts"
    $script:server = [IO.Path]::GetFullPath((Join-Path $root $(if ($env:OS -eq "Windows_NT") { "apps/mcp/jobpilot-mcp.exe" } else { "apps/mcp/jobpilot-mcp" })))
    @(& $script -Api "$address/api" -Credential $login -Write:$Write 6>&1 | ForEach-Object { "$_" })
}
function Assert-That { param([bool]$Holds, [string]$What) if (-not $Holds) { throw "agent-token-test: $What`n$($asked.Body)`n$($printed -join "`n")" } }
function Get-Shown { $found = @($printed | Where-Object { $_ -match "claude mcp add" }); Assert-That ($found.Count -eq 1) "one command"; $found[0].Trim() }
function Test-Scope {
    param([string[]]$Expected)
    $scopes = ($asked.Body | ConvertFrom-Json).scopes
    $scopes -is [array] -and $scopes.Count -eq $Expected.Count -and @(0..($Expected.Count - 1) | Where-Object { $scopes[$_] -cne $Expected[$_] }).Count -eq 0
}
function Get-ParseError {
    param([string]$Line)
    $errors = $null
    $null = [System.Management.Automation.Language.Parser]::ParseInput($Line, [ref]$null, [ref]$errors)
    $errors.Count
}
$template = "claude mcp add --scope user jobpilot -e JOBPILOT_TOKEN=<token> -e JOBPILOT_API_URL=http://api.example.test -- <path to jobpilot-mcp>"

$printed = Get-Printed "not built"
Assert-That ((Get-Shown) -ceq $template) "a template without the binary"
Assert-That ((Get-ParseError $template) -gt 0) "PowerShell refuses the template"
Assert-That (($printed -join "`n") -match "make mcp") "it says to build the server first"
Assert-That (Test-Scope "read") "a read-only token asks for a list of one scope"

$printed = Get-Printed "built here" -built -Write
$command = Get-Shown
Assert-That (Test-Scope "read", "write") "a token that can write asks for both scopes"
Assert-That ((Get-ParseError $command) -eq 0) "the command can be run"
$words = [scriptblock]::Create($command).Ast.EndBlock.Statements[0].PipelineElements[0].CommandElements | ForEach-Object { if ($null -ne $_.Value) { $_.Value } else { $_.Extent.Text } }
Assert-That (($words -join "|") -ceq "claude|mcp|add|--scope|user|jobpilot|-e|JOBPILOT_TOKEN=jpat_example|-e|JOBPILOT_API_URL=http://api.example.test|--|$server") "the command names the built binary as one argument"
Assert-That (@($printed | Where-Object { $_ -ceq "jpat_example" }).Count -eq 1) "the token stands on a line of its own"
Assert-That (($printed -join "`n") -match "already registered, replace the token in it") "it says when not to add a connector"
Assert-That (($printed -join "`n") -match "JOBPILOT_TOKEN_FILE") "it says what a script needs"

foreach ($checkout in 'a $variable', 'run $(whoami)', "it's", 'back`tick', 'a & b') {
    $printed = Get-Printed $checkout -built
    Assert-That ((Get-Shown) -ceq $template) "a template for a path a shell would change: $checkout"
    Assert-That ($printed -ccontains "The server is built at: $server") "the path to fill in: $checkout"
}

$printed = Get-Printed "built here" -built -address 'http://api.example.test/$tenant'
Assert-That ((Get-Shown) -ceq $template.Replace("http://api.example.test", "<API address>")) "a template for an address a shell would change"
Assert-That ($printed -ccontains 'The API address is: http://api.example.test/$tenant') "the address to fill in"
Write-Host "agent-token-test: all passed"
