# filedo/engineclient

Pure-Go (`CGO_ENABLED=0`), MIT-licensed ([`../LICENSE`](../LICENSE)) Windows client package inside
`module filedo` ([`../go.mod`](../go.mod)) implementing `WINDOWS-FILE-ENGINE` 0.1. It provides a
self-contained client for discovering, probing, invoking, cancelling, and interpreting local
`filedo.exe` operations from Go Windows applications and workers.

## Overview and scope

- **Contracts implemented and reused:** `WINDOWS-FILE-ENGINE` 0.1 (reusing `SIBLING-INVOCATION` 0.6,
  `APP-COMMANDS` 0.14, `CLI-EVENT-STREAM` 0.27, `FDSEC-BEHAVIOUR` 2.0, `FDD-BEHAVIOUR` 2.1, and
  `INSTALL-TRUST` 1.2).
- **Dependency boundary:** Go standard library plus `golang.org/x/sys` (`golang.org/x/sys/windows`
  and `golang.org/x/sys/windows/registry`) only. Zero CGO, zero internal `filedo/*` imports, and zero
  dependency on `filedoserv` or `servwire`.
- **Execution model:** Tier A one-shot CLI (`CREATE_NO_WINDOW`, null stdin, Windows Job Object with
  kill-on-close, `--json`, optional `--events` and `--stop-file`) is the universal baseline. Tier B
  resident stdio NDJSON (`schemaVersion: 1`, default verb `engine serve`, idle timeout `60 s`)
  auto-activates when advertised in `commands --json` and transparently downgrades to Tier A when
  absent or on pre-mutation start failure, crash, malformed NDJSON, or timeout.
- **State and log hygiene:** non-`vd` calls isolate `FILEDO_STATE_DIR` and pass `nohist` when
  advertised. Credentials pass only via child environment variables (`pe:<VAR>`). Calls with
  `SecretEnv` (such as `pe:<VAR>` container operations) route directly over Tier A one-shot child
  environments (`tier-b-secret-env`) and never serialize secrets into Tier B NDJSON frames
  (FILEDO-1800). Raw stdout, stderr, user paths, and English `message` strings are never surfaced
  through diagnostic helpers.
- **Call statistics are not part of the isolation:** they are a diagnostic switch of the PC, off
  unless the person switched it on, and then hosted calls add lines (verbs and numbers, no path or
  password) under `%LOCALAPPDATA%\FileDO\callstat\`, by design. The kit does not touch the switch; a
  host that must leave no line sets `FILEDO_CALL_STATISTICS=0` in the child environment, or moves the
  lines with `FILEDO_CALL_STATISTICS_DIR`.

## Public API

### Client lifecycle and defaults

- `New(cfg Config) *Client` - builds a client with safe defaults (`DefaultProbeTimeout` `5s`,
  `DefaultCancelGrace` `5s`, `DefaultIdleTimeout` `60s`, `DefaultShutdownGrace` `2s`,
  `DefaultResidentVerb` `"engine serve"`, `DefaultEventPollInterval` `50ms`,
  `DefaultMaxStdoutBytes` `16 MiB`, `DefaultMaxStderrBytes` `1 MiB`,
  `DefaultMaxNDJSONLineBytes` `16 MiB`, `NDJSONSchemaVersion` `1`).
- `Config` - `AppEnvPrefix`, `LegacyExeEnvNames`, `MinCLIVersion`, `AppDir`, `StateDir`,
  `ProbeTimeout`, `CancelGrace`, `IdleTimeout`, `CallTimeout`, `DisableTierB`, `ResidentVerb`,
  `Cache`.
- `(*Client).Config() Config`, `(*Client).Cache() *ManifestCache`, `(*Client).Close() error`
  (idempotent EOF shutdown of any active Tier B session).

### Discovery and manifest probing

- `(*Client).Resolve(ctx context.Context) ResolvedCopy` and
  `(*Client).ResolveFor(ctx context.Context, op string, requiredOptions ...string) ResolvedCopy` -
  read-only absolute-path resolution in order: `<APP>_FILEDO_DISABLE=1|true` -> `<APP>_FILEDO_EXE`
  and `LegacyExeEnvNames` -> shared installed `filedo.exe` (`SIBLING-INVOCATION` 0.6, skipping
  `filedo.carried`) -> private carried `<realAppDir>\filedo\filedo.exe` or flat `<realAppDir>\filedo.exe` with sibling
  `filedo.carried` -> fallback. On ties or higher shared version (`shared >= carried`), prefers the
  shared copy; otherwise prefers the newer carried copy.
- `(*Client).FilterOptionalFlags(copy ResolvedCopy, op string, optionalFlags ...string) []string`.
- `ResolvedCopy` (`Exe`, `Source`, `Carried`, `ModTimeUTC`, `Manifest`, `Fallback`, `FallbackDetail`,
  `Available()`) and `CopySource` (`SourceDisabled`, `SourceEnvOverride`, `SourceLegacyOverride`,
  `SourceSharedRegistry`, `SourceSharedAppCmd`, `SourceSharedPath`, `SourceSharedSetup`,
  `SourceSharedWinGet`, `SourceSharedStore`, `SourceCarried`).
- `Manifest`, `Family`, `Operation`, `ParseManifest(data []byte) (*Manifest, error)` (indexes
  strictly `families[].operations[]` and each operation's `options[]`, never `commands[]` alone),
  `(*Manifest).HasOperation`, `HasOption`, `Operation`, `SupportsAll`, `SupportsNohist`,
  `FilterOptionalFlags`.
- `ManifestCache`, `ManifestCacheKey`, `ManifestProber`, `NewManifestCache()`, `Get`, `Put`,
  `GetOrProbe`, `Len`, `Clear` (keyed by `(Exe, LastWriteTimeUtc, cliVersion)`).
- `ParseCLIVersion`, `CompareCLIVersion`, `CLIVersionAtLeast`.

### Execution

- `(*Client).Run(ctx, req) (*RunResult, error)` and
  `(*Client).RunWithCopy(ctx, copy, req) (*RunResult, error)` - auto-activate Tier B when eligible
  (`SupportsTierB`, not `ShareDiskManagerState` `vd`, no `SecretEnv`, no custom `EventsPath` or
  `StopFilePath`, matching `StateDir`) and transparently downgrade to Tier A otherwise or on
  pre-mutation transport defects.
- `(*Client).SupportsTierB(copy ResolvedCopy) bool`.
- `(*Client).RunTierA(ctx, req) (*RunResult, error)` and
  `(*Client).RunTierAWithCopy(ctx, copy, req) (*RunResult, error)` - force Tier A one-shot execution.
- `RunRequest` (`Verb`, `Args`, `RequiredOptions`, `WorkDir`, `StateDir`, `ShareDiskManagerState`,
  `DisableNohist`, `SecretEnv`, `BaseEnv`, `EventsPath`, `StopFilePath`, `OnEvent`, `CancelGrace`,
  `EventPollInterval`, `StderrRules`, `MaxStdoutBytes`, `MaxStderrBytes`, `Timeout`, `Mutating`,
  `ReadOnly`, `Copy`, `SourceSeen`).
- `RunResult` (`Verb`, `Source`, `Response`, `Outcome`, `Decision`, `ExitCode`, `Verdict`,
  `Stopped`, `ForcedTermination`, `MatchedStderrTokens`, `EventCount`, `EventProtocolErr`,
  `Transport`, `DowngradedFromTierB`, `TierBDowngradeCode`, `Diagnostic()`, `HasStderrToken()`,
  `SafeSummary()`).
- `TransportKind` (`TransportNone`, `TransportTierA`, `TransportTierB`), `TierBSession` (`Active()`,
  `Call()`, `Close()`), `PreparedInvocation`, `PrepareTierAInvocation`, `PrepareTierBArgv`,
  `IsVDOperation`, `IsMutatingOperation`.

### Responses, events, NDJSON, and fallback boundary

- `Response`, `ResponseItem`, `UndoInfo`, `ParseResponse(raw []byte) (*Response, error)` (handles
  both flat `undoAvailable`/`undoRunId` and nested `undo.available`/`undo.runId`; keeps raw `message`
  unexported), `(*Response).OutcomeSummary()`, `(*Response).SafeCounts()`.
- `OutcomeSummary` and `Verdict` (`VerdictPassed`, `VerdictFailed`, `VerdictDone`, `VerdictStopped`,
  `VerdictNotProven`).
- `FallbackKind` closed set: `FallbackMissingExecutable`, `FallbackMissingCarriedMarker`,
  `FallbackBlockedOrQuarantined`, `FallbackStartFailed`, `FallbackUnsupportedVerbOrOption`,
  `FallbackInvalidOutput`, `FallbackEngineCrashBeforeMutation`.
- `FallbackDecision`, `FallbackError`, `FallbackKindOf`, `ShouldFallback`, `ClassifyStartError`,
  `ClassifyOutcome`, `IsOperationalCode`, `IsOperationalFailure`, `IsContainerExitCode` (band
  `20-24`).
- `StreamEvent`, `StreamEventKind` (`run`, `step`, `progress`, `finding`, `note`, `result`),
  `RunEvent`, `StepEvent`, `ProgressEvent` (`Percent()`, `ItemsPercent()`, `BytesPercent()`,
  `IsIndeterminate()`), `FindingEvent`, `ResultEvent`, `ParseEventLine`, `EventTailer`
  (`NewEventTailer`, `Poll`, `Offset`, `ProtocolError`), `EventProtocolError`, `CrossCheckVerdict`.
- `NDJSONFrameKind` (`call`, `cancel`, `event`, `result`), `NDJSONCallFrame`, `NDJSONCancelFrame`,
  `NDJSONFrame`, `MarshalCallFrame`, `MarshalCancelFrame`, `ParseNDJSONFrame`, `NDJSONReader`
  (`NewNDJSONReader`, `ReadFrame`), `NDJSONProtocolError` (`IsMalformed()`, `IsSchemaMismatch()`).

### Controlled Folder Access

In block mode (`EnableControlledFolderAccess` = `1`, the `Policies` registry path first) a
`permission` / `access-denied` answer counts as `FallbackBlockedOrQuarantined` when the answer
reports no completed item, and so does `target-missing` when the host set
`RunRequest.SourceSeen` (WINDOWS-FILE-ENGINE 0.3 rule 16). Every run through `Client` and
`TierBSession.Call` applies it; `ClassifyOutcome` alone stays a pure token classifier.

### Credential and diagnostic log hygiene

- `CredentialArg(envVarName string) (string, error)` (returns `pe:<VAR>`),
  `ValidateArgsHygiene(args []string, secretEnv map[string]string) error`,
  `ErrCredentialOnCommandLine`.
- `StderrLineRule`, `DestinationNameStderrRule`, `MatchStderrLines(rawStderr []byte, rules []StderrLineRule) []string`.
- `DiagnosticRecord`, `SanitizeDiagnosticToken(s string) string`, `(*Client).Diagnostic(...)`,
  `(*RunResult).Diagnostic()`, `(*RunResult).SafeSummary()`.

### Usage example

```go
package main

import (
	"context"
	"log"
	"path/filepath"

	"filedo/engineclient"
)

func main() {
	client := engineclient.New(engineclient.Config{
		AppEnvPrefix: "MYAPP",
		StateDir:     filepath.Join(`C:\Users\alice\AppData\Local\MyApp`, "filedo-state"),
	})
	defer client.Close()

	res, err := client.Run(context.Background(), engineclient.RunRequest{
		Verb: "exists",
		Args: []string{"exists", `C:\Work\input.txt`},
	})
	if res != nil && res.Decision.AllowFallback {
		// Engine or transport defect: run the in-process fallback.
		log.Printf("engine fallback: %s", res.SafeSummary())
		return
	}
	if err != nil {
		log.Printf("engine error: %s", res.SafeSummary())
		return
	}
	// Structured operational result or success: never retry in-process.
	log.Printf("engine result: %s", res.SafeSummary())
}
```

## Conformance mapping (`WINDOWS-FILE-ENGINE` 0.1)

Rung 1 unit and static cases (`E1-E6`):

| Case | Area | Implementation files | Test functions |
| --- | --- | --- | --- |
| `E1` | Capability manifest (`families[].operations[]` only) and cache | `manifest.go`, `manifest_windows.go`, `client.go` | `TestParseManifest_FamiliesOnlyAndOptions`, `TestParseManifest_RejectsInvalidAndHigherVersion`, `TestCLIVersionComparison`, `TestManifestCache_KeyAndConcurrency`, `TestParseManifest_RepoCliCommandsJSON`, `TestClient_DefaultsResolveCacheAndDiagnostics` |
| `E2` | Hybrid read-only discovery order and version tie-break | `discover.go`, `discover_windows.go`, `client.go` | `TestResolve_E2DisableSwitchShortCircuits`, `TestResolve_E2OverrideAndLegacyAlias`, `TestResolve_E2SharedSourcesAndRelativePathSkipped`, `TestResolve_E2CarriedMarkerAndTieBreak`, `TestResolve_E2MissingCarriedMarkerAndMissingExe`, `TestResolve_E2NestedAndFlatCarriedCoexistence`, `TestResolve_E2OperationOptionFilter`, `TestParseShellOpenCommand` |
| `E3` | Exact fallback boundary matrix (7 defects vs operational codes and `20-24`) | `fallback.go`, `response.go`, `types.go` | `TestShouldFallback`, `TestClassifyStartError`, `TestClassifyOutcome_E3FallbackBoundaryMatrix`, `TestSafeDiagnosticsDoNotLeakPathsOrSecrets`, `TestParseResponse_FullAppCommands014`, `TestParseResponse_UndoAndListShapes`, `TestParseResponse_RejectsInvalidAndUnsupportedSchema` |
| `E4` | Host-isolated `FILEDO_STATE_DIR`, `nohist`, `vd` opt-out, Tier A Job Object, events, stop-file, credential/log hygiene | `hygiene.go`, `job_windows.go`, `tier_a.go`, `tier_a_windows.go`, `events.go`, `response.go` | `TestPrepareTierAInvocation_E4StateIsolationAndVDOptOut`, `TestCredentialEnvHygieneAndStderrMatching`, `TestJobObject_AssignResumeAndTerminate`, `TestJobObject_KillOnClose`, `TestEventTailer_PartialLinesAndOffsets`, `TestParseEventLine_ProgressIndeterminateAndFinding`, `TestParseEventLine_VersionGate`, `TestEventTailer_StopsOnHigherMajorSchema`, `TestCrossCheckVerdict`, `TestTierA_StateIsolationVDOptOutSecretEnvAndRedaction`, `TestTierA_EventsPartialAndVersionGate`, `TestTierA_StopFileGracefulDefectAndForcedJobKill` |
| `E5` | Tier B `schemaVersion: 1` NDJSON framing, version gate, idle/EOF/cancel, transparent Tier A downgrade | `ndjson.go`, `tier_b.go`, `tier_b_windows.go`, `client.go` | `TestNDJSONMarshal_CallAndCancelFrames`, `TestParseNDJSONFrame_EventsResultsUnknownsAndRedaction`, `TestParseNDJSONFrame_SchemaVersionGate`, `TestNDJSONReader_ChunkedPartialUTF8MultiFrameAndErrors`, `TestTierB_LazyStartReuseNohistAndEvents`, `TestTierB_SchemaVersionRefusalNotProvenNoDowngrade`, `TestTierB_IdleTimeoutAndCleanEOFClose`, `TestTierB_InBandCancelGraceDefectAndForcedTerminate`, `TestTierB_AutoActivationAndTransparentDowngrade`, `TestTierBWindows_LiveSessionStateIsolationIdleAndClose`, `TestTierBWindows_InBandCancelKillsGrandchildViaJobObject`, `TestTierBWindows_LiveCrashAndTimeoutDowngradeToTierA` |
| `E6` | Pure-Go hygiene (stdlib + `golang.org/x/sys` only, zero `filedo/*`, zero CGO, `CGO_ENABLED=0` build) | All `engineclient/*.go` files | `TestPackageHygiene_E6`, `TestPackageBuildCGOZero_E6` |

Rung 2 live-engine integration cases (`E7-E13`) are the `TestLiveEngine_*` tests of
`live_engine_windows_test.go`. They skip unless `FILEDO_LIVE_EXE` names a `filedo.exe` that advertises
`engine serve`; `tests/prove-engine-serve.ps1` in the FileDO checkout sets it and runs them, and
every FileDO release runs them on the shipped `filedo.exe`.
Rung 3 product and platform acceptance cases (`E14-E16`) run in each adopting product repository.

## Export and vendoring for downstream Go Windows repositories

FileDO's root [`../go.mod`](../go.mod) declares the frozen module anchor `module filedo`, and
release tags follow `v<yyMMddHHmm>` (for example `v2612260100`). Because `engineclient/` imports
only the Go standard library and `golang.org/x/sys`, downstream repositories can adopt it without
editing any import inside `engineclient/*.go`. Keep [`../LICENSE`](../LICENSE) (MIT) alongside any
vendored copy.

### Option 1 (recommended): Vendored snapshot with `.sha256` verification

Copy the `.go` files from `engineclient/` (omit `*_test.go` for a minimal snapshot, or include them
to run `E1-E6` in downstream CI) plus `LICENSE` into a local directory such as
`internal/engineclient/` in the consumer repository, then record a deterministic SHA-256 manifest:

```powershell
$dst = 'internal/engineclient'
New-Item -ItemType Directory -Force -Path $dst | Out-Null
Copy-Item -Path '<FileDO>\engineclient\*.go' -Destination $dst -Force
Copy-Item -Path '<FileDO>\LICENSE' -Destination $dst -Force

$lines = Get-ChildItem -LiteralPath $dst -Filter '*.go' |
    Sort-Object Name |
    ForEach-Object {
        $hash = (Get-FileHash -LiteralPath $_.FullName -Algorithm SHA256).Hash.ToLowerInvariant()
        "$hash  $($_.Name)"
    }
$lines | Set-Content -LiteralPath (Join-Path $dst 'engineclient.sha256') -Encoding utf8NoBOM
```

Verify the snapshot locally and in CI (fails on checksum mismatch, missing file, or unexpected `.go`
file):

```powershell
$dst = 'internal/engineclient'
$expected = @{}
foreach ($line in Get-Content -LiteralPath (Join-Path $dst 'engineclient.sha256')) {
    if (-not $line.Trim()) { continue }
    $parts = $line -split '\s+', 2
    if ($parts.Count -ne 2) { throw "Malformed checksum line: $line" }
    $expected[$parts[1]] = $parts[0].ToLowerInvariant()
}
$actualFiles = @(Get-ChildItem -LiteralPath $dst -Filter '*.go' | Sort-Object Name)
foreach ($f in $actualFiles) {
    if (-not $expected.ContainsKey($f.Name)) { throw "Unlisted file: $($f.Name)" }
    $got = (Get-FileHash -LiteralPath $f.FullName -Algorithm SHA256).Hash.ToLowerInvariant()
    if ($got -ne $expected[$f.Name]) { throw "SHA-256 mismatch for $($f.Name): expected $($expected[$f.Name]), got $got" }
    $expected.Remove($f.Name) | Out-Null
}
if ($expected.Count -gt 0) { throw "Missing vendored files: $($expected.Keys -join ', ')" }
```

Ensure the consumer `go.mod` requires `golang.org/x/sys` (currently `v0.34.0` in FileDO) and builds
with `CGO_ENABLED=0`:

```powershell
go get golang.org/x/sys@v0.34.0
$env:GOOS = 'windows'; $env:GOARCH = 'amd64'; $env:CGO_ENABLED = '0'
go build ./internal/engineclient
```

#### Migrating `doc-html-translate` (`epub2html:D2HTML-0442`) from `internal/carried`

1. Vendor `engineclient/*.go` and `LICENSE` with `engineclient.sha256` as above into
   `internal/engineclient/` (or consume via Option 2 below).
2. Construct the client with `AppEnvPrefix: "D2HTML"`,
   `LegacyExeEnvNames: []string{"DOCHT_FILEDO"}`, and a per-user `StateDir` under
   `%LOCALAPPDATA%\doc-html-translate\filedo-state`.
3. Replace `internal/carried` discovery, probing, Job Object, and JSON parsing calls with
   `Client.Run` / `Client.RunWithCopy`.
4. Trigger the in-process fallback strictly when `res.Decision.AllowFallback` is `true` (never on
   structured operational failures), and log only `res.SafeSummary()`.
5. Keep `D2HTML_FILEDO_DISABLE=1` parity verified in CI (`E14`), then remove `internal/carried`.

### Option 2: Versioned Go module release

1. **Current repository layout (`module filedo`, release tags `v<yyMMddHHmm>`):** fetch the tagged
   source archive (for example `https://github.com/SerZhyAle/FileDO/archive/refs/tags/v2612260100.tar.gz`)
   or check out the release tag under `third_party/filedo`, verify the archive against its `.sha256`,
   and point the consumer `go.mod` at it:

   ```go
   require filedo v0.0.0

   replace filedo => ./third_party/filedo
   ```

   Then import `"filedo/engineclient"` in Go source files.

2. **If a standalone `engineclient/go.mod` submodule is published in a future release:** pin it with
   `go get github.com/SerZhyAle/FileDO/engineclient@v<semver>` and rely on `go.sum` checksum
   verification.

### Minimal GitHub Actions CI step

```yaml
- name: Verify vendored engineclient and build with CGO_ENABLED=0
  shell: pwsh
  run: |
    $dst = 'internal/engineclient'
    $expected = @{}
    foreach ($line in Get-Content -LiteralPath (Join-Path $dst 'engineclient.sha256')) {
      if (-not $line.Trim()) { continue }
      $hash, $name = $line -split '\s+', 2
      $expected[$name] = $hash.ToLowerInvariant()
    }
    foreach ($f in Get-ChildItem -LiteralPath $dst -Filter '*.go' | Sort-Object Name) {
      if (-not $expected.ContainsKey($f.Name)) { throw "Unlisted file: $($f.Name)" }
      $got = (Get-FileHash -LiteralPath $f.FullName -Algorithm SHA256).Hash.ToLowerInvariant()
      if ($got -ne $expected[$f.Name]) { throw "SHA-256 mismatch: $($f.Name)" }
      $expected.Remove($f.Name) | Out-Null
    }
    if ($expected.Count -gt 0) { throw "Missing files: $($expected.Keys -join ', ')" }
    $env:GOOS = 'windows'; $env:GOARCH = 'amd64'; $env:CGO_ENABLED = '0'
    go test -count=1 ./internal/engineclient
```

## Local verification

From the FileDO repository root:

```powershell
$env:GOOS = 'windows'; $env:GOARCH = 'amd64'; $env:CGO_ENABLED = '0'
go test -count=1 -v -run 'TestPackageHygiene_E6|TestPackageBuildCGOZero_E6' ./engineclient/
go test -count=1 ./engineclient/
```

When changing `engineclient/` inside the FileDO checkout, also run `scripts/compile-check.ps1` and
`build.ps1 -Fast` (and `packaging/check-internal-docs.ps1` after documentation changes).
