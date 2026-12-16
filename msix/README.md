# FileDO - Microsoft Store (MSIX) publishing

Everything the Store leg needs, from the reserved name to the submitted listing. Publishing is
**manual** in the last step (the Store has a submission API and the `msstore` CLI, but FileDO makes
no write call through either), and the free path needs no code-signing certificate: the package is
uploaded **unsigned** and Microsoft re-signs it at certification. Nothing here tags, uploads or
submits anything; that is [`RELEASE.md`](../RELEASE.md) and the owner's decision. A read-only
preflight runs before the tag (`release.ps1`, see [`RELEASE.md`](../RELEASE.md) "The one manual step"); it never writes to the Store.

| Path | Role |
| --- | --- |
| `AppxManifest.xml` | Manifest **template**: placeholders for the identity and version, `runFullTrust`, two applications (the window and the console tool), five languages. |
| `build-msix.ps1` | version, build both exes, stage, logos, fill manifest, `makeappx pack`, **read the packed manifest back and assert it**. Three modes: Store, `-SelfSign`, `-Register`; the packaged Explorer command only with `-ExplorerCommand` (section 7). |
| `msix-manifest.ps1` | Manifest generation and the Explorer-command package check, shared by `build-msix.ps1` and `test-store-tools.ps1` (dot-sourced; runs nothing on its own). |
| `stage/resources.pri` | Generated resource index. It is what lets Windows select the target-size and unplated forms of the 44 px logo; never edit or package a PRI by hand. |
| `identity.json` | The reserved Store identity, recorded once (**absent until the name is reserved**, see section 2). |
| `listing/<code>.txt` | The listing copy per language (`en ru uk de fr`) + `shared.txt`. **The single source**; the console is a render target. |
| `build-store-listing-csv.ps1` | Patches a fresh Partner Center export with `listing/*.txt`, keeping the export's own style. |
| `make-screenshots.ps1` | Captures the window per page and language into `screenshots/`. |
| `make-demo.ps1` | Records the demo for the site and the READMEs - a speed test of a drive, then duplicate files in a photo folder - into `docs/assets/demo.mp4`, `demo.gif` and `demo-poster.jpg` (section 5a). |
| `screenshots/` | `<page>-<locale>.png`, 1600x1000 at 100% DPI (up to 1920 px wide), dark theme. Order = `DesktopScreenshot1..5`. |
| `make-store-logos.ps1` | Renders the optional Partner Center "Store logos" set from the product's master SVG `assets/identity/master/filedo-mark.svg` (headless Edge) into `store-logos/<locale>/`, reading every size and corner alpha back, and records the hash of the drawing it read in `store-logos/master-sha256.txt` (the identity manifest's `renderedFrom`). Writes files only. Run it through `assets/make-product-icons.ps1 -StoreLogos` at a release. The poster and box art compose the master and the canonical product name `FileDO` on `master.background` (`#0A100C`, `PRODUCT-IDENTITY` rule 6); a new language is one code in the script's `$locales`. |
| `../assets/identity/renditions/msix/` | The 19 package logos (`Square44x44Logo` with its target-size and unplated forms, `Square71x71Logo`, `Square150x150Logo`, `StoreLogo`), written by `assets/make-product-icons.ps1` and listed with their SHA-256 in `assets/identity/identity-manifest.json` (PRODUCT-IDENTITY). `build-msix.ps1` copies them into the package byte for byte and draws none. |
| `store-logos/<locale>/` | One complete set per listing language (`en-us ru uk de fr`): `poster-720x1080/1440x2160` (9:16), `box-1080x1080/2160x2160` (1:1), `tile-300x300/150x150/71x71`. The tiles carry no words and are identical everywhere. Upload by hand in the listing's Store logos section: the larger of each pair. |
| `store-listing.md` | What the CSV does **not** carry: the `runFullTrust` justification, the export-compliance answer, the privacy declaration. |
| `test-store-tools.ps1`, `testdata/` | Self-test of the listing sources, the manifest template (including the default-off Explorer command) and the CSV builder, with a negative case for each refusal (no Partner Center session, no build). |
| `stage/`, `out/` | Generated, git-ignored. `out/FileDO_<ver>.msix` is what you upload. |

## 1. Prerequisites

```powershell
winget install Microsoft.WindowsSDK.10.0.26100                                 # makeappx.exe, signtool.exe
go install github.com/josephspurrier/goversioninfo/cmd/goversioninfo@v1.4.1   # PE version + manifest, as in CI
# Go and .NET 10 SDK (`dotnet`, for filedo_win.exe) must be present too.
```

## 2. Identity - reserve once, record once

Two values are **account-wide** and are the defaults of `build-msix.ps1`:
`Publisher = CN=F98ACEDB-1E22-4C39-AF63-F9FCFE807DCD`, `PublisherDisplayName = SZA`.
Only `Package/Identity/Name` is per product, and it exists only after the name is reserved:

1. Partner Center > **Apps and games > New product > MSIX or PWA app** > reserve the name **FileDO**.
   The reservation is permanent: choose the spelling once.
2. **Product > Product identity**: read `Package/Identity/Name`, `Publisher`, `PublisherDisplayName`.
   The other SZA products follow `SZA.<name>` (`SZA.CyrFlip`, `SZA.StreamsPlayer`,
   `SZA.Doc-HTML-Translate`), so `SZA.FileDO` is the *expected* value - confirm it on that page, do not assume it.
3. Record it here, once, exactly as shown (this is a frozen anchor: changing it orphans installed copies):

```json
{
  "IdentityName": "<Package/Identity/Name>",
  "Publisher": "CN=F98ACEDB-1E22-4C39-AF63-F9FCFE807DCD",
  "PublisherDisplayName": "SZA",
  "StoreId": "<9N.. product id>",
  "PackageFamilyName": "<Name>_fdk7e19xt9z9j",
  "IarcRatingId": "<from section 6>"
}
```

**Reserved identity** - done, recorded in `msix\identity.json` on **2026-09-22**:
Name `SZA.FileDO` | Store ID `9PH1LPCMRG83` | PFN `SZA.FileDO_fdk7e19xt9z9j` | IARC `-` (section 6, at
the first submission). The product sits **In draft**; the reservation expires if nothing is submitted
within three months of that date, i.e. by **2026-12-22**.

A **bare build can no longer produce a Store-invalid package**: without an identity (`-IdentityName`
or `identity.json`) the script refuses, and it also refuses any Publisher that is not a
`CN=<GUID>` (the old placeholder `CN=SerZhyAle` is what once made a bare build Store-invalid).

## 3. Build the package

```powershell
.\msix\build-msix.ps1                                  # Store package (identity from identity.json)
.\msix\build-msix.ps1 -IdentityName "SZA.FileDO"       # or pass it explicitly (must equal identity.json)
.\msix\build-msix.ps1 -Stamp 2609211530                # pin to a release tag's stamp (release.ps1 does this)
```

A Store build with `-Stamp X` refuses unless the sources equal tag `vX`
(`git diff --quiet vX HEAD -- . ':!winget'` and no change or untracked file outside `winget\`). If main has
moved on, build from a `git worktree add` of the tag.

Output `out\FileDO_<ver>.msix` (unsigned) and a `.sha256`. What it does and asserts:

- **Version.** The stamp `yyMMddHHmm` (the tag without the `v`) is parsed as a real date and remapped
  mechanically to `YY.(M*100+D).HHmm.0`, e.g. `2609211530` gives `26.921.1530.0`. Revision 0, every part
  <= 65535, no leading zeros (`HHmm` goes through an int cast). `filedo.exe` inside prints the same stamp
  (checked by a smoke run). The remap is monotonic, but it must also exceed the version already published
  in the dashboard - look.
- **Binaries** are built as the release workflow builds them: `goversioninfo` embeds the PE version info
  and `cmd\filedo\app.manifest` (UTF-8 code page, long paths), `-trimpath`, `CGO_ENABLED=0`, no `-s -w`.
  self-contained `.NET 10` `win-x64` runtime files (`filedo_win.dll`, `coreclr.dll`, and the 5-language satellites) ship loose beside `filedo_win.exe`.
- **Read-back.** The packed `AppxManifest.xml` is opened from the `.msix` and checked: Identity
  Name/Publisher/Version, PublisherDisplayName, exactly one capability (`runFullTrust`), every
  `Executable` and logo present, the 16/24/32/48/256 target-size/unplated logo variants and
  `resources.pri`, all five manifest languages, and no hidden application. A mismatch aborts before the
  file is offered.
- **No Explorer command by default** (AUD-17-F1). A default build packs no `FileDOShell.dll` and its manifest
  declares neither `windows.fileExplorerContextMenus` nor `windows.comServer`; the read-back fails a default
  package that carries any of the three. `-ExplorerCommand` inverts it (section 7).

### Two applications, and the "headless" rule

The package ships the window (`FileDOGui`, tile **FileDO**) and the console tool (`FileDO`, tile **FileDO CLI**,
alias `filedo` on PATH). The console tile is **visible** on purpose: the Store rejects a hidden application
(`AppListEntry="none"`) at upload with *"The package specifies a headless app. You don't have permission to
create a headless app"* - measured on this account with doc-html-translate. If the upload is refused anyway:

| Flag | Shape |
| --- | --- |
| `-Cli visible` (default) | two Start-menu tiles, `filedo` on PATH |
| `-Cli hidden` | the original shape; only for an account that holds the `HeadlessAppBypass` waiver |
| `-Cli none` | the window only; the CLI file stays in the package but there is no `filedo` alias |

WACK has its own opinion about this shape, and it is worth knowing before the upload rather than after:
its *Application count* test fails the two-application package with *"The Microsoft Store does not support
a package containing more than one applications defined in the manifest."* The test is marked optional and
the overall verdict stays a warning, so it is not automatically a refusal - but it is the same ground the
headless rule stands on, and `-Cli none` is the answer if Partner Center agrees with it.

### Test the package locally

```powershell
.\msix\build-msix.ps1 -Register     # no certificate, needs Developer Mode; registers the staged layout
.\msix\build-msix.ps1 -SelfSign     # signed with a self-signed cert; trusting it needs an ADMIN import (printed)
Get-AppxPackage SZA.FileDO.LocalTest | Remove-AppxPackage   # undo either
```

Both use the fixed test identity `SZA.FileDO.LocalTest` / `CN=SZA-LocalTest` and write
`FileDO_<ver>_LOCALTEST.msix`, which can never be mistaken for the upload. `Add-AppxPackage` installs but
does not launch: start from the Start menu or `explorer.exe shell:AppsFolder\<PFN>!FileDOGui`, and open a
**new** terminal for `filedo`.

Measured on Windows 11 build 26200 with a packaged process (`GetPackageFullName` confirmed): the
`fdsec reveal` sandbox is written to the real `%LOCALAPPDATA%\FileDO\reveal`, not into the package's
`LocalCache`, so a handler outside the package can read it. Older builds were not tested; if a reviewer
reports that *Open a secret file* cannot open the copy, look at file-system write virtualization first.

### Check it before submitting it

```powershell
# from an ADMIN PowerShell - appcert refuses to run, or even to print its help, without one
.\msix\build-msix.ps1 -SelfSign
.\msix\test-store-package.ps1 -TrustTestCert
```

`test-store-package.ps1` runs the Windows App Certification Kit
(`%ProgramFiles(x86)%\Windows Kits\10\App Certification Kit\appcert.exe`, its own kit directory - not the
SDK `bin\<version>\x64` where `makeappx` and `signtool` live) over the local-test package, and checks that
the privacy-policy URL the listing carries answers 200 (Store policy 10.5). `-TrustTestCert` imports the
self-signed certificate that `-SelfSign` exported, because appcert installs what it tests.

Read the verdict from the report, not from the exit code: appcert returns 0 for a session that ran and
found failures, and rolls an *optional* test's FAIL up into `OVERALL_RESULT=WARNING`. The script prints
every test that is not `PASS` with the Store's own wording. Required failures or warnings block the
check; optional findings remain visible advisories, as defined by Microsoft's
[Desktop Bridge test policy](https://learn.microsoft.com/windows/uwp/debug-test-perf/windows-desktop-bridge-app-tests).
The raw overall verdict is preserved, so a passing required-test gate can still carry an overall
`WARNING`. A missing or malformed result cannot pass. The report itself stays at `msix\out\wack-report.xml`.

What it cannot tell you: anything about the reserved Store identity or Microsoft's re-signing. The
local-test package has neither, and both are decided at upload.

## 4. The listing

1. **Add every language first**: the submission > Store listings > *Manage additional languages*
   (`en-us` is there already; add `ru`, `uk`, `de`, `fr`). An import cannot create a column, and a language
   that is not already there has its copy dropped **silently**.
2. **Export** the listing and save it as `msix\out\listingData.export.csv`. Take a fresh export every time:
   it carries the current asset URLs and defines which columns the next import accepts.
3. Self-test, then merge:

```powershell
.\msix\test-store-tools.ps1                            # sources + builder (once per change to either)
.\msix\build-store-listing-csv.ps1 -FillNothing        # byte-identical round trip on THIS export, or stop
.\msix\build-store-listing-csv.ps1 -Screenshots        # first submission: copy + screenshots
.\msix\build-store-listing-csv.ps1 -Refresh ReleaseNotes   # every later release: "What's new" only
```

The builder **refuses** (exit 1, no file and no folder written) whatever would lose a language at import: a
shipped language with no column in the export or no `listing\<code>.txt` (the export retained from 2026-09-22 has
no `de` or `fr` column, so it refuses that file until a fresh export has them), a cell over its cap counted
after CRLF normalisation, a repeated search term, and more than **21 words** across a language's seven search
terms (WINDOWS-STORE 0.2; 22 was never measured), and in the export's own dialect a record break that is not
the export's, a mixed in-cell break, or an open last quoted cell (WINDOWS-STORE 0.3, item B). Each refusal names the language, the field, the length and the
deck file: fix the deck, never the console.

4. **Import** `msix\out\store-import\` - the folder, in the console's own folder picker. The CSV and the
   images travel together. (The console offers no zip upload; the builder still writes `store-import.zip`
   only as a copy to keep.) Rules that were measured, all of them:
   - The import is **all-or-nothing per language**, and *only* per language: on 2026-09-22 one file put
     `en-us`, `ru` and `uk` in completely - text and all five screenshots each - while `de` and `fr` were
     refused. The console named the two languages and gave **no field-level detail**, so the failing field
     has to be found by bisection.
   - A refusal can be **whole**: the report may be empty and its progress label need not name the offending
     language or field. Bisect with complete files based on the last accepted fresh draft export - never by
     blanking cells to narrow it.
   - **Bisect with `-Only`.** Because the builder fills only *empty* cells, a re-run after a partial import
     targets exactly the languages that failed; `-Only Description`, `-Only 'Feature*'`, `-Only 'SearchTerm*'`,
     `-Only ReleaseNotes` are four small files, and the first one refused names the field. Start from a file
     that is a **byte-identical copy of the export**: if even that is refused, nothing in the copy is at fault.
   - A bare CSV upload cannot carry new screenshots, and **a bare file name in the cell is refused even
     through the folder/zip import**. The value has to be the path *including the import root folder's
     name* - `store-import/capacity-ru.png` - which is what the export's Type column means by "Relative
     path (or URL to file in Partner Center)". Measured 2026-09-22: `capacity-ru.png` on its own answers
     "The value you provided is not valid (capacity-ru.png)" and drops all five languages, text included.
     The builder writes the prefix and archives the folder itself, so the paths resolve inside the zip.
     Partner Center turns them into its own asset URLs, which the next export carries.
   - A listing is **Incomplete** until it has a description *and* a screenshot, and the console reports nothing.
   - Never copy `OverrideLogosForWin10 = True` into a language with no `StoreLogo` rows of its own.
   - The builder writes the export back in **the export's own style**. A real export is UTF-8 with BOM,
     CRLF between records, LF inside cells, minimal quoting and no final newline, and the builder reproduces
     exactly that; the canon's "no BOM, every field quoted" line describes a different target and is left to
     the first real import to settle. `-FillNothing` is the guard either way.
   - **Verify the acceptance**: after the import, re-export the draft and compare its bytes with the file that
     was uploaded (WINDOWS-STORE 0.2). That needs a Partner Center session, so nothing here automates it, and
     the 2026-09-22 import was never checked this way. Record the date and the result under "Where the listing
     stands" below, and keep the import report with the submission record, outside the repository.
5. `ReleaseNotes` is refreshed per release with `-Refresh ReleaseNotes`. **On a first submission the Store's
   own guidance is to leave "What's new in this version" blank**; it was sent anyway on 2026-09-22 and
   `en-us`, `ru` and `uk` accepted it, so it is not what refuses a language - but it is the first thing to
   drop if certification objects.
6. Two content rules from the same page, neither enforced at import: the description must carry **no URLs**
   (ours ends with the GitHub link in all five languages - the designated place is the support website
   field on Properties), and product features are capped at 200 characters and 20 items.

**Where the listing stands (2026-12-16).** Submission 11 (`26.1216.1400`, WPF window release) was sent to
certification on 2026-12-16 with updated copy for `en-us`, `ru` and `uk` (patched into the 3-language export
by hand because `de` and `fr` are still marked Removed in Partner Center), while `en-us`, `ru` and `uk` still
show the five 2026-10-01 WinForms screenshots. Do not cancel or edit Submission 11. Local repository assets are
now ready for the next submission once Submission 11 reaches `Published`: all 25 WPF screenshots in
`msix/screenshots/` were captured on the stage machine (`en-us`, `ru`, `uk`, `de`, `fr`, 1600x1000, dark),
`msix/listing/*.txt` carries current copy within the 21-word search-term cap in all five locales, and
`msix/store-logos/{en-us,ru,uk,de,fr}/` holds the rendered Store logo sets.

**Replacing existing screenshots and re-adding `de` and `fr` (next submission after Submission 11 is Published).**
`build-store-listing-csv.ps1` never overwrites an existing screenshot asset URL cell (`WINDOWS-STORE` 0.3 item A)
and refuses an export that lacks a shipped language column (`WINDOWS-STORE` rule 7). Run these steps in order:

1. In Partner Center, open the new submission > **Store listings > Manage additional languages** and add
   German (`de`) and French (`fr`).
2. In the existing `en-us`, `ru` and `uk` listing pages, remove the five old WinForms desktop screenshots so
   their `DesktopScreenshot1..5` cells export empty.
3. Export the listing to `msix\out\listingData.export.csv` and verify the round trip:
   `.\msix\build-store-listing-csv.ps1 -FillNothing` (must print `byte-identical` and exit 0).
4. Build the 5-language import folder with all 25 WPF screenshots:
   `.\msix\build-store-listing-csv.ps1 -Screenshots` (add `-Refresh ReleaseNotes` if updating version copy).
5. Import `msix\out\store-import\` in Partner Center, verify every language (`en-us`, `ru`, `uk`, `de`, `fr`)
   shows Complete with its description and five WPF screenshots, and upload `msix\store-logos\de\` and
   `msix\store-logos\fr\` (the larger of each pair plus the three tiles).
6. Re-export the draft and compare its bytes with the imported file (`WINDOWS-STORE` 0.2), then record the
   date and outcome here.

## 5. Screenshots

Run screenshot captures on the **stage machine** through `windows-stage.ps1 run` (skill `windows-stage`),
not on the owner's desktop. Push the staged/built folder (`msix\stage` or `dist\bin`),
`msix\make-screenshots.ps1`, `scripts\filedo-cli.ps1` and `filedo_wpf\Localization.vb`:

```powershell
.\msix\build-msix.ps1 -Register                            # stages the exes locally
pwsh -NoProfile -File "<sza-plugin-root>/tools/harness/devices/windows-stage.ps1" run -Base . `
    -Push "msix\stage,msix\make-screenshots.ps1,scripts\filedo-cli.ps1,filedo_wpf\Localization.vb" `
    -Command "& .\msix\make-screenshots.ps1 -OutDir msix\screenshots" `
    -Pull "msix\screenshots" -Out "."                      # 5 pages x 5 languages, dark, about 3.5 minutes

# Light set or one shot (replace -Command above):
#   & .\msix\make-screenshots.ps1 -Theme light -OutDir msix\screenshots
#   & .\msix\make-screenshots.ps1 -Language en -Page capacity -OutDir msix\screenshots
```

The script chooses each page's rail row through **UI Automation** - every row is named `rail:<key>` and
has a default action (APP-BEHAVIOUR rule 9) - so it clicks nothing, but it does bring the window to the
top for a few seconds per shot and parks the mouse pointer in a corner: running on the stage keeps the
owner's desktop undisturbed. It snapshots and restores `HKCU\Software\FileDO` settings, kills the window
instead of closing it (a graceful close writes the window placement), sizes the client area in design pixels
scaled by the window's DPI, and never saves a shot in which a control painted as a WinForms red-cross
placeholder. **Dark is the default** and is the Store set; `-Theme light` makes the other half of the
APP-STYLE light/dark pair. (The light theme used to paint the selected rail row as exactly that placeholder -
an `OverflowException` in the palette's colour mix, fixed in `Theme.vb`.) Before each shot the target box's
drive row ("C:\ (label, NTFS, ..)") is rewritten to the bare root, so the volume label of the machine that
takes the shot never reaches the listing (AUD-61-F5). `-Live` grabs the real screen instead of `PrintWindow`,
to tell a real defect from an artefact. Store rule: PNG, 1366x768 up to 3840x2160.

## 5a. Demo recording

Run demo recording on the **stage machine** via `windows-stage.ps1 run`. Make sure `ffmpeg` is present on
stage first (`windows-stage.ps1 setup -Package Gyan.FFmpeg`):

```powershell
pwsh -NoProfile -File "<sza-plugin-root>/tools/harness/devices/windows-stage.ps1" setup -Package Gyan.FFmpeg
pwsh -NoProfile -File "<sza-plugin-root>/tools/harness/devices/windows-stage.ps1" run -Base . `
    -Push "dist\bin,msix\make-demo.ps1,scripts\filedo-cli.ps1,filedo_wpf\Localization.vb" `
    -Command "& .\msix\make-demo.ps1 -Exe .\dist\bin\filedo_win.exe -OutDir out" `
    -Pull "out" -Out "docs\assets"
```

The demo is one silent run through the window: the speed test of a drive, then the duplicate files of a photo
folder, about half a minute. Rows and buttons are pressed through their accessible default action, paths are
typed as `WM_CHAR` messages to the box's edit control (so the page updates its target and its command line
as for real typing), the page is scrolled with wheel messages, and the frames are the window's own
`PrintWindow` image, so nothing else on the screen is recorded. The mouse pointer and the click rings are
drawn onto the frames afterwards from the log of what was pressed where; ffmpeg writes the H.264 MP4 without
an audio track and the GIF, and the poster is the frame before the speed test starts.

The demo drive is a `subst` letter (`-Drive`, default `T:`) over generated files, so no real disk or folder
name appears; `HKCU\Software\FileDO` is snapshotted and restored, the state directory is a scratch one, run
reports are off for the run (with them on, the result names a folder inside the user's profile), the target
box's volume label is rewritten to the bare root before the first frame, and the session log and the event
files the window writes during the run are deleted afterwards. Record on the primary display (stage has a
single 1920x1080 display): on a display whose scaling differs from the system's the window draws its boxes with a
smaller font.
## 6. Submission click path (manual)

**First submission**: Apps and games > FileDO >
1. **Packages**: upload `out\FileDO_<ver>.msix`. A *headless app* refusal here means `-Cli none` (section 3).
2. **Store listings**: import (section 4). Check each language shows a description **and** screenshots.
3. **Properties**: every field of that page is written out in `store-listing.md` (category
   `Utilities + tools` > `Backup + manage`, secondary `Security`, personal information **yes**, privacy
   policy URL, support website and contact). Copy from there, decide nothing in the console.
   Product declarations: **uses cryptography = yes** and the answer in `store-listing.md` (export compliance).
4. **Age ratings**: file a **fresh IARC questionnaire** - the SZA portfolio rating id belongs to a different
   content profile and does not transfer. Answer honestly: a local storage utility, no accounts, purchases, ads
   or user-to-user content. A stricter rating than the other SZA apps is a *coverage regression* to decide before
   the release, not after. Record the resulting id in `identity.json`.
5. **Pricing and availability**: Free, all markets offered to the other SZA apps (never fewer than a previous release).
6. Data collection form: **no data collected** (no networking code, no `internetClient` capability), consistent
   with `docs/privacy.html`. Paste the `runFullTrust` justification from `store-listing.md`.
7. Submit for certification (a few business days).

**Update**: *Create new submission* > replace the package (same identity, higher version) > `-Refresh ReleaseNotes`
import > submit. Then **update over the real prior install** and check the version, the listing and the notes -
a fresh install cannot catch an identity mistake.

## 7. What the Store build does not do

- **No Explorer context-menu entries** - neither classic registry keys nor, by default, the packaged Explorer
  command. SP-0020 (built 2026-09-25, not released) can declare the `File DO..` group as a packaged Explorer
  command - `FileDOShell.dll`, built by `shellext\build-shellext.ps1` and hosted in a COM surrogate - which is
  what reaches the Windows 11 first-level menu. It is **opt-in at build time** (AUD-17-F1, owner decision
  2026-09-26): only `build-msix.ps1 -ExplorerCommand` builds and stages the DLL and keeps the
  `desktop4:FileExplorerContextMenus` verb and the `com:SurrogateServer` class in the manifest (the template
  carries both; a default build removes them). `release.ps1` never passes the switch, so the Store package
  matches the listing and README ("no Explorer entries"). With the switch, `build-msix.ps1` fails the package
  if the DLL is missing or the CLSID of the verb, the COM class and the DLL source disagree; without it, it
  fails a package that carries either extension or the DLL. Use it for local proofs
  (`-SelfSign -ExplorerCommand`, `-Register -ExplorerCommand`). A Store package built with it must not be
  uploaded until SP-0020's exit criterion and SP-0005 G3 are met and the listing and README change in one
  edit. The package always declares the `.fd-sec` association, so double-clicking a container starts the GUI
  with that file.
- The package also declares `.fdd` (SP-0004 T6.27) for the GUI app: a double-click starts
  `filedo_win.exe "<x.fdd>"`, which in the package opens the container's info and export page. It declares
  **no verb** - this build cannot mount (a packaged app can neither configure the iSCSI initiator nor elevate),
  so Mount / Mount read-only / Unmount exist only in the MSI's `DiskContainerIntegration` feature and
  `filedo vd register`. `build-msix.ps1` fails a package whose `.fdd` declaration is missing, repeated, carries
  a verb or an Explorer command, or lacks its logo (`Test-DiskContainerAssociation`, `msix-manifest.ps1`), and
  `test-store-tools.ps1` proves that check on the template.
- `filedo fdsec register` must **not** be advertised for this build. Inside the package it refuses as a usage error
  (exit 2) and writes nothing: Windows keeps a packaged app's `Software\Classes` writes to the app, where Explorer
  never looks, and the command lines would point into `C:\Program Files\WindowsApps\..`, which Explorer cannot run.
  `filedo vd register` refuses the same way, as unsupported (exit 6, the vd family's class).
- The window bundles self-contained `.NET 10` (`win-x64`); the manifest floor
  (`10.0.18362.0`) is kept unchanged for Store compatibility. The MSI and zip channels have no such floor.
