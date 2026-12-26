// Package hvguests reads the list of Hyper-V guests for "filedo query vm" and
// changes a guest's state for "filedo vm ..", both also for the filedoserv
// service, which answers the allowed account (FILEDO-1107, FILEDO-1440).
package hvguests

// Guest is one Hyper-V guest as the script prints it and the answer carries it.
type Guest struct {
	Name           string   `json:"name"`
	ID             string   `json:"id"`
	State          string   `json:"state"`
	UptimeSeconds  int64    `json:"uptimeSeconds"`
	MemoryBytes    int64    `json:"memoryBytes"`
	ProcessorCount int      `json:"processorCount"`
	Generation     int      `json:"generation"`
	Addresses      []string `json:"addresses"`
	Disks          []string `json:"disks"`
}

// Prelude opens every Hyper-V script: it stops with 81 when this computer has no
// Hyper-V, and gives the scripts Fail-Vm, which maps "the caller may not manage
// Hyper-V" (a VirtualizationException over a ServerConnectionException) to 82 and
// rethrows anything else.
const Prelude = `if (-not (Get-Command Get-VM -ErrorAction SilentlyContinue) -or -not (Get-Service vmms -ErrorAction SilentlyContinue)) { exit 81 }
function Fail-Vm($e) {
  $i = $e.Exception.InnerException
  if ($i -and $i.GetType().Name -eq 'ServerConnectionException') { exit 82 }
  throw $e
}
`

// ListBody follows the line that sets $n (the one name wanted, or $null) and
// Prelude; it prints the guests as a JSON array and exits 83 when $n names none.
const ListBody = `try { $all = @(Get-VM) } catch { Fail-Vm $_ }
if ($n -ne $null) {
  $all = @($all | Where-Object { $_.Name -ieq $n })
  if ($all.Count -eq 0) { exit 83 }
}
$out = @(foreach ($v in $all) {
  $ips = @()
  try { $ips = @(Get-VMNetworkAdapter -VM $v | ForEach-Object { $_.IPAddresses } | Where-Object { $_ }) } catch { }
  $disks = @()
  try { $disks = @(Get-VMHardDiskDrive -VM $v | ForEach-Object { $_.Path } | Where-Object { $_ }) } catch { }
  [pscustomobject]@{
    name = [string]$v.Name
    id = [string]$v.Id
    state = [string]$v.State
    uptimeSeconds = [int64]$v.Uptime.TotalSeconds
    memoryBytes = [int64]$v.MemoryAssigned
    processorCount = [int]$v.ProcessorCount
    generation = [int]$v.Generation
    addresses = @($ips | ForEach-Object { [string]$_ })
    disks = @($disks | ForEach-Object { [string]$_ })
  }
})
ConvertTo-Json -InputObject @($out) -Compress -Depth 4
`
