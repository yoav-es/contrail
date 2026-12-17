# Share the running app at a temporary HTTPS address, e.g. to show it to
# someone. Run from the project folder, with the app up (docker compose up -d):
#
#   .\scripts\share.ps1
#
# It starts the tunnel service (see docker-compose.yml), finds the
# https://....trycloudflare.com address and prints it (also copied to the
# clipboard, and as a QR code to scan with a phone). Press Enter (or Ctrl+C)
# to stop sharing.
# (Closing the window instead leaves the tunnel on: run the script again and
# press Enter, or: docker compose --profile tunnel rm --stop --force tunnel)
#
# Anyone with the address can use the app while it is shared: the web app
# only, with a request limit per visitor (web/nginx.conf). The address is new
# every time, and it works only while this computer is on.

Set-Location (Split-Path -Parent $PSScriptRoot)

# Run docker quietly and stop on failure. Docker writes its progress to stderr,
# which Windows PowerShell would report as errors, so success is judged by the
# exit code instead.
function Invoke-Docker {
    $output = & docker @args 2>&1
    if ($LASTEXITCODE -ne 0) {
        throw "docker $($args -join ' ') failed:`n$($output -join "`n")"
    }
    return ($output -join "`n")
}

# Draw a QR code of the text in the console, to open it on a phone by pointing
# the camera at the screen. qrencode runs in a throwaway Alpine container, so
# nothing is installed here. It prints each square as two characters ("##" dark,
# "  " light); every two rows of squares become one line of half blocks, drawn
# in black and white so the code scans on dark and light terminals alike.
function Show-QrCode([string]$text) {
    $ascii = Invoke-Docker run --rm alpine:3.25 sh -c `
        'apk add --no-cache -q libqrencode-tools >/dev/null 2>&1 && qrencode -t ASCII -m 2 "$1"' `
        qr $text
    $rows = @($ascii -split "`r?`n" | Where-Object { $_ -match '^[# ]+$' } | ForEach-Object {
        $line = $_
        , @(for ($x = 0; $x -lt $line.Length; $x += 2) { $line[$x] -eq '#' })
    })
    if ($rows.Count % 2) { $rows += , @($rows[0] | ForEach-Object { $false }) }

    $upperHalf = [char]0x2580  # top half: foreground colour; bottom half: background
    for ($y = 0; $y -lt $rows.Count; $y += 2) {
        Write-Host '  ' -NoNewline
        for ($x = 0; $x -lt $rows[$y].Count; $x++) {
            $top = if ($rows[$y][$x]) { 'Black' } else { 'White' }
            $bottom = if ($rows[$y + 1][$x]) { 'Black' } else { 'White' }
            Write-Host $upperHalf -NoNewline -ForegroundColor $top -BackgroundColor $bottom
        }
        Write-Host ''
    }
}

function Stop-Sharing {
    Write-Host "`nStopping the tunnel..."
    try {
        Invoke-Docker compose --profile tunnel rm --stop --force tunnel | Out-Null
        Write-Host 'Stopped. The address no longer works.'
    }
    catch {
        Write-Host "  Could not remove the tunnel: $($_.Exception.Message.Split("`n")[0])" -ForegroundColor Yellow
    }
}

$exitCode = 0
try {
    # The tunnel forwards to web; without it the address would only show errors
    $web = Invoke-Docker compose ps --format '{{.State}}' web
    if ($web -notmatch 'running') {
        throw 'The app is not running. Start it first: docker compose up -d'
    }

    Write-Host 'Starting the tunnel...'
    # A fresh container, so its log holds only this run's address
    Invoke-Docker compose --profile tunnel up -d --force-recreate --no-deps tunnel | Out-Null

    $url = $null
    $deadline = (Get-Date).AddSeconds(60)
    while (-not $url -and (Get-Date) -lt $deadline) {
        Start-Sleep -Seconds 2
        $log = Invoke-Docker compose logs tunnel
        $found = [regex]::Match($log, 'https://[a-z0-9-]+\.trycloudflare\.com')
        if ($found.Success) { $url = $found.Value; break }

        # Cloudflare limits how many quick tunnels one address may start; when
        # it refuses, cloudflared exits, so there is no point waiting on
        if ($log -match 'status 429') {
            throw ('Cloudflare is refusing new quick tunnels from this network for now ' +
                '(too many started recently). Wait 10-15 minutes and run the script once.')
        }
        $state = Invoke-Docker compose --profile tunnel ps --all --format '{{.State}}' tunnel
        if ($state -match 'exited|dead') {
            $last = ($log -split "`r?`n" | Where-Object { $_ -match '\S' } | Select-Object -Last 3) -join "`n  "
            throw "The tunnel stopped before giving an address. Its last lines:`n  $last"
        }
    }
    if (-not $url) {
        throw 'The tunnel did not print an address within a minute. See: docker compose logs tunnel'
    }

    Set-Clipboard -Value $url
    Write-Host ''
    Write-Host "  Contrail is shared at:  $url" -ForegroundColor Green
    Write-Host '  (copied to the clipboard; it can take a few seconds to start answering)'
    Write-Host "  The Live page:          $url/live"
    Write-Host ''
    try {
        Write-Host '  Or scan this with the phone camera:'
        Write-Host ''
        Show-QrCode $url
        Write-Host ''
    }
    catch {
        # Only a convenience: sharing works without it
        Write-Host "  (No QR code: $($_.Exception.Message.Split("`n")[0]))"
    }
    Write-Host '  Anyone with this address can open the app while this window is open.'
    Read-Host '  Press Enter to stop sharing' | Out-Null
}
catch {
    # A short message instead of PowerShell's error dump
    Write-Host ''
    Write-Host "Sharing failed: $($_.Exception.Message)" -ForegroundColor Red
    $exitCode = 1
}
finally {
    # Runs on success, on failure and on Ctrl+C
    Stop-Sharing
}
exit $exitCode
