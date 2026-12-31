# vault.ps1: your Obsidian vaults in iCloud Drive on the tablet (Browser > Obsidian).
#   vault.cmd                 link (it asks for the code the tablet shows, once), then keep running
#   vault.cmd <tablet ip>     the same, when it doesn't find the tablet by itself
#   vault.cmd startup on|off  start with Windows, minimised / not any more
#   vault.cmd forget          unlink
# Leave its window open: the tablet reads and saves notes through it. Over Wi-Fi, no USB.
$ErrorActionPreference = 'Continue'
$dir = "$HOME\.margin\bin"
$exe = Join-Path $dir 'margin-vault.exe'
New-Item -ItemType Directory -Force $dir | Out-Null
if (Get-Process margin-vault -ErrorAction SilentlyContinue) {
    if ($args.Count -eq 0) { Write-Host "It's already running, in another window." -ForegroundColor Yellow; exit 0 }
} elseif (Get-Command go -ErrorAction SilentlyContinue) {
    Push-Location (Join-Path $PSScriptRoot 'cli')
    go build -o $exe .
    $built = $LASTEXITCODE
    Pop-Location
    if ($built -ne 0) { Write-Host "build failed" -ForegroundColor Red; exit 1 }
}
if (-not (Test-Path $exe)) { Write-Host "Go isn't installed on this PC: it's needed to build this once." -ForegroundColor Red; exit 1 }
& $exe vault @args
exit $LASTEXITCODE
