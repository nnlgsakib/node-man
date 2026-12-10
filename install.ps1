# node-man install from Windows: copies install.sh (and node-man.yaml, when next to it) to your
# Linux server and runs it there over SSH. It asks its questions in this window.
#
#   powershell -ExecutionPolicy Bypass -File install.ps1 [root@203.0.113.1]
#
# Needs the OpenSSH client (built into Windows 10 and 11: Settings, Apps, Optional features).
param([string]$Server)
$ErrorActionPreference = 'Stop'
foreach ($c in 'ssh', 'scp') {
  if (-not (Get-Command $c -ErrorAction SilentlyContinue)) {
    throw "$c not found: Settings, Apps, Optional features, add 'OpenSSH Client'."
  }
}
$here = Split-Path -Parent $MyInvocation.MyCommand.Path
$files = @(Join-Path $here 'install.sh')
if (-not (Test-Path $files[0])) { throw "install.sh must be next to install.ps1 ($here)" }
$yaml = Join-Path $here 'node-man.yaml'
if (Test-Path $yaml) { $files += $yaml }
if (-not $Server) { $Server = Read-Host 'Server (user@ip, a root login; e.g. root@203.0.113.1)' }
if ($Server -notmatch '^[\w.-]+@[\w.:-]+$') { throw "not user@host: $Server" }

Write-Host "== copying to $Server"
ssh $Server 'mkdir -p /root/node-man-install'
if ($LASTEXITCODE) { throw 'SSH failed: check the address and your key or password.' }
scp @files "${Server}:/root/node-man-install/"
if ($LASTEXITCODE) { throw 'copy failed' }
# Windows line endings would break the script on Linux
ssh $Server "sed -i 's/\r$//' /root/node-man-install/install.sh"
Write-Host "== running install.sh on $Server"
ssh -t $Server 'bash /root/node-man-install/install.sh'
exit $LASTEXITCODE
