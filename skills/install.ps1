# Plandillo: installs the agent skills and registers the Plandillo MCP server in Claude Code and Codex on Windows.
# PLANDILLO_URL supplies the MCP endpoint; the client signs in through the browser, so no credential passes through here.
& {
  $ErrorActionPreference = 'Stop'
  $endpoint = $env:PLANDILLO_URL
  if (-not $endpoint) { throw 'Set PLANDILLO_URL to the MCP endpoint' }
  $client = if ($env:PLANDILLO_CLIENT) { $env:PLANDILLO_CLIENT } else { 'all' }
  if (@('all', 'codex', 'claude-code') -notcontains $client) { throw 'PLANDILLO_CLIENT must be codex, claude-code or all.' }

  $skills = @{}
#plandillo-skills#
  function Install-Skills($dir) {
    foreach ($name in $skills.Keys) {
      $folder = Join-Path $dir $name
      New-Item -ItemType Directory -Force -Path $folder | Out-Null
      [IO.File]::WriteAllText((Join-Path $folder 'SKILL.md'), $skills[$name] + "`n") # UTF-8 without a BOM
    }
  }

  $hasClaude = $client -ne 'codex' -and (Get-Command claude -ErrorAction SilentlyContinue)
  $hasCodex = $client -ne 'claude-code' -and (Get-Command codex -ErrorAction SilentlyContinue)
  if (-not $hasClaude -and -not $hasCodex) {
    if ($client -eq 'all') { throw 'Neither claude nor codex is in PATH. Install one of them and run this again.' }
    throw "Install $client and run its Plandillo setup again."
  }
  if ($hasClaude) { Install-Skills (Join-Path (Join-Path $HOME '.claude') 'skills') }
  if ($hasCodex) { Install-Skills (Join-Path (Join-Path $HOME '.agents') 'skills') }

  # Windows PowerShell 5.1 turns redirected stderr of a program into an error; "remove" fails when nothing is registered.
  $ErrorActionPreference = 'Continue'
  if ($hasClaude) {
    claude mcp remove plandillo --scope user *> $null
    claude mcp add --scope user --transport http plandillo $endpoint
    if ($LASTEXITCODE -ne 0) { throw 'Claude Code: skills installed, but claude mcp add failed.' }
    Write-Host 'Claude Code: skills installed, MCP server added'
    Write-Host 'To authorize Plandillo in your browser, run: claude mcp login plandillo'
    Write-Host 'Claude Code before 2.1.186 has no such command: run claude, enter /mcp, pick plandillo, then Authenticate.'
    Write-Host 'Start a new Claude Code session after signing in.'
  }
  if ($hasCodex) {
    codex mcp remove plandillo *> $null
    codex mcp add plandillo --url $endpoint
    if ($LASTEXITCODE -ne 0) { throw 'Codex: skills installed, but codex mcp add failed.' }
    Write-Host 'Codex: skills installed, MCP server added'
    Write-Host 'If you still need to sign in, run: codex mcp login plandillo'
  }
}
