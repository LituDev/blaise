# Runs every program that tools/build-windows-tests.sh made, in the given folder.
param([Parameter(Mandatory)][string]$Folder)
# Read back by internal/testdata/run/cabi and process.
$env:BLAISE_CABI_SET = 'a=b ' + [char]0xE9
$bad = @()
$all = @(Get-ChildItem -Path $Folder -Filter *.exe | Sort-Object Name)
if ($all.Count -eq 0) { Write-Output 'no programs to run'; exit 1 }
foreach ($exe in $all) {
  $out = Join-Path $Folder 'out.txt'
  $err = Join-Path $Folder 'err.txt'
  $p = Start-Process $exe.FullName -NoNewWindow -PassThru -RedirectStandardOutput $out -RedirectStandardError $err
  $null = $p.Handle # else the exit code is not kept
  $why = ''
  if (-not $p.WaitForExit(120000)) { $p.Kill(); $why = 'still running after two minutes' }
  elseif ($p.ExitCode -ne 0) { $why = "exit code $($p.ExitCode)" }
  if ($why -eq '') { Write-Output "ok    $($exe.Name)"; continue }
  $bad += $exe.Name
  Write-Output "FAIL  $($exe.Name): $why"
  Get-Content $out, $err | Select-Object -Last 40
}
Write-Output "$($all.Count - $bad.Count) of $($all.Count) passed"
if ($bad.Count -ne 0) { exit 1 }
