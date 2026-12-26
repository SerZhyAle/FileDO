# The colour lab's contact sheet (FILEDO-0588): one PNG per Commander scheme and mode and per GUI shell
# mode, for the owner's eye. A capture aid, not a gate. Takes built programs; meant for the stage machine.
#   colour-sheet.ps1 -Out <folder> [-Commander <filedo_commander.exe>] [-Gui <filedo_win.exe>]
# Exit 0: both programs wrote pictures. Exit 1: a program is missing or wrote none. A red colour row does
# not fail this script; the program's own exit code is printed.
param(
    [Parameter(Mandatory)][string]$Out,
    [string]$Commander = (Join-Path $PSScriptRoot '..\filedo_commander\bin\Release\net10.0-windows\win-x64\filedo_commander.exe'),
    [string]$Gui = (Join-Path $PSScriptRoot '..\filedo_wpf\bin\Release\net10.0-windows\win-x64\filedo_win.exe')
)

$folder = (New-Item -ItemType Directory -Force -Path $Out).FullName
$saved = $env:FILEDO_COLOUR_SHEET
$failed = $false
try {
    $env:FILEDO_COLOUR_SHEET = $folder
    foreach ($run in @(@{ Exe = $Commander; Prefix = 'commander' }, @{ Exe = $Gui; Prefix = 'gui' })) {
        if (-not (Test-Path -LiteralPath $run.Exe)) {
            Write-Host "FAIL  not built: $($run.Exe)"
            $failed = $true
            continue
        }
        $started = Get-Date
        $p = Start-Process -FilePath $run.Exe -ArgumentList '--selftest', 'colour-lab' -Wait -PassThru
        $made = @(Get-ChildItem -LiteralPath $folder -Filter "$($run.Prefix)-*.png" | Where-Object LastWriteTime -ge $started)
        Write-Host "$($run.Prefix): $($made.Count) pictures, lab exit $($p.ExitCode)"
        if ($made.Count -eq 0) { $failed = $true }
    }
}
finally {
    $env:FILEDO_COLOUR_SHEET = $saved
}
Write-Host "folder: $folder"
exit ([int]$failed)
