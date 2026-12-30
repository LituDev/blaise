# Rebuilds fixture.winmd from fixture.cs with the .NET Framework compiler
# that ships with Windows. Run on Windows from this directory.
$csc = "$env:WINDIR\Microsoft.NET\Framework64\v4.0.30319\csc.exe"
& $csc /nologo /target:library /unsafe /out:fixture.winmd fixture.cs
exit $LASTEXITCODE
