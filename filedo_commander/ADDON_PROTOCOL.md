# FileDO Commander Add-on Protocol (AddonChannel v1)

This note defines how third-party out-of-process add-ons integrate with FileDO Commander over
`AddonChannel` version `1` and the `addon.json` manifest format version `1`.

## 1. Process model and framing

- Each add-on runs as its own child process started by Commander with `stdin`, `stdout`, and `stderr`
  redirected and no visible console window.
- Any programming language or runtime may be used as long as it reads and writes UTF-8 JSON lines on
  standard input and output (one JSON object per line, no BOM, LF terminated).
- Write diagnostic logs only to `stderr` (Commander drains `stderr` continuously so the child never
  blocks). Never write non-JSON text to `stdout`.
- Every message in both directions carries integer `"v": 1` (`AddonChannel.Version`) and integer
  `"id"` matching the request to its response.
- Commander starts an add-on lazily on its first request and stops all running add-ons on exit.

## 2. Manifest (`addon.json` v1)

Place `addon.json` in the add-on's folder. Commander never auto-installs files dropped into its
add-ons folder; an owner must explicitly install the manifest. Installed state, enable/disable flags,
and per-add-on timeouts are stored in `<AppData>\FileDO\Commander\addons\addons.json`.

Required and optional fields:

| Field | Type | Required | Rules |
| --- | --- | --- | --- |
| `manifestVersion` | integer | yes | Must be `1`. |
| `channelVersion` | integer | yes | Must match Commander's `AddonChannel.Version` (`1`). |
| `id` | string | yes | Matches `^[a-z0-9][a-z0-9._-]{0,63}$`; built-in id `phone` is reserved. |
| `name` | string | yes | Non-empty display name. |
| `version` | string | yes | Non-empty version string. |
| `description` | string | no | Optional human description. |
| `kinds` | string[] | yes | Non-empty subset of `place`, `column`, `viewer`, `action`. |
| `executable` | string | yes | Relative to `addon.json` or rooted path; file must exist. |
| `arguments` | string[] | no | Optional command-line arguments passed via `ArgumentList`. |
| `defaultTimeoutSeconds` | integer | no | Optional default timeout in seconds (`1` to `300`, default `15`). |
| `place` | object | no | Optional `{ "label": string, "writable": bool }`. |
| `columns` | object[] | for `column` | Non-empty array of `{ "id", "name", "type", "align", "extensions" }`. |
| `extensions` | string[] | for `viewer` | Non-empty array of extensions (normalized lowercase `.ext` or `*`). |
| `actions` | object[] | for `action` | Non-empty array of `{ "id", "name", "scope", "extensions" }`. |

Allowed column `type` values: `text`, `number`, `size`, `date`. Allowed `align` values: `left`,
`right`. Allowed action `scope` values: `file`, `folder`, `selection`, `any`.

Example:

```json
{
  "manifestVersion": 1,
  "channelVersion": 1,
  "id": "example.meta",
  "name": "Example metadata",
  "version": "1.0.0",
  "description": "Reports custom columns, previews, and actions.",
  "kinds": ["place", "column", "viewer", "action"],
  "executable": "example-meta.exe",
  "arguments": ["--serve"],
  "defaultTimeoutSeconds": 15,
  "place": { "label": "Example", "writable": true },
  "columns": [
    { "id": "tag", "name": "Tag", "type": "text", "align": "left", "extensions": ["*"] }
  ],
  "extensions": [".example", ".txt"],
  "actions": [
    { "id": "inspect", "name": "Inspect", "scope": "any", "extensions": ["*"] }
  ]
}
```

## 3. Policy restrictions

- **Store build:** External executable add-ons are disabled in the Microsoft Store (packaged) build of
  FileDO Commander. Built-in add-ons (`phone`) continue to work.
- **No binary plugins:** Commander never loads Total Commander binary plugin files (`.dll`, `.wdx`,
  `.wdx64`, `.wlx`, `.wlx64`, `.wcx`, `.wcx64`, `.wfx`, `.wfx64`). Manifests naming these extensions
  are rejected at load time and refused again before launch.
- **Owner control:** Removing an add-on drops it from `addons.json` and stops its running process
  without deleting the external add-on's own files on disk.

## 4. Channel messages (`AddonChannel` v1)

Request envelope:

```json
{ "v": 1, "id": 1, "op": "hello" }
```

Success reply:

```json
{ "v": 1, "id": 1, "ok": true, "name": "Sample add-on" }
```

Failure reply (`code` is optional and maps to a localized Commander text key when recognized):

```json
{ "v": 1, "id": 1, "ok": false, "error": "Human readable reason", "code": "optional.key" }
```

Progress message (zero or more lines before the final reply with the same `id`):

```json
{ "v": 1, "id": 1, "progress": { "done": 65536, "total": 262144 } }
```

Cancellation request (no reply required):

```json
{ "v": 1, "id": 2, "op": "stop", "target": 1 }
```

### Standard operations

- `hello`: returns `{ "ok": true, "name": string, "version": string, "kinds": string[] }`. Commander does not
  send it today; it is there for testing by hand.
- `list` (`place`): `{ "path": "sub/folder" }` -> `{ "ok": true, "items": [{ "name", "folder", "size", "modified" }] }`. `modified` is UTC FILETIME ticks (`0` if unknown).
- `read` (`place`): `{ "path": "sub/file.bin", "file": "C:\\temp\\out.bin" }` -> `{ "ok": true }`.
- `write` (`place`): `{ "path": "sub/file.bin", "file": "C:\\src\\in.bin" }` -> `{ "ok": true }`.
- `mkdir` (`place`): `{ "path": "sub/new" }` -> `{ "ok": true }`.
- `delete` (`place`): `{ "path": "sub/item" }` -> `{ "ok": true }`.
- `columns` (`column`): `{ "paths": ["C:\\a.txt"], "fields": ["<colId>"], "path": "C:\\a.txt" }` (`path` only for one file) -> `{ "ok": true, "values": { "<path>": { "<colId>": value } } }`.
- `view` (`viewer`): `{ "path": "C:\\a.txt" }` -> `{ "ok": true, "format": "text", "title": string, "text": string }`.
- `action` (`action`): `{ "action": "<actionId>", "paths": ["..."], "folder": "..." }` -> `{ "ok": true, "message": string, "refresh": bool }`.

## 5. Timeouts, crashes, and restart

- Every request runs against the add-on's configured timeout (between `1` and `300` seconds, falling
  back to `AddonHost.DefaultLimit`, currently `15` seconds).
- On timeout, Commander kills the hung child process tree, records the timeout count and message,
  reports the failure without freezing either panel, and starts a fresh process on the next request.
- On unexpected exit (crash), Commander completes all pending requests belonging to that dead
  process with an error, records the crash count and exit code, and restarts on the next request.
- If a reply carries a `"v"` other than `1`, Commander stops the process and reports a channel
  version mismatch.

## 6. Testing with `--addon-sample`

`filedo_commander.exe --addon-sample` runs an in-repo reference add-on implementing all four kinds
(`place`, `column`, `viewer`, `action`), optionally backed by a folder:

```
filedo_commander.exe --addon-sample
filedo_commander.exe --addon-sample C:\path\to\scratch-folder
```

- Any target segment named `hang` (or action `hang`) sleeps indefinitely to exercise timeout and
  process termination.
- Any target segment named `crash` (or action `crash`) exits immediately with code `42` to exercise
  crash detection and restart.
- Run `filedo_commander.exe --selftest addons` to execute the focused add-on self-test suite.
