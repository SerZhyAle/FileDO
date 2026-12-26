package main

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"time"

	"golang.org/x/term"

	"filedo/callstat"
	"filedo/fdsec"
)

// Reveal (spec 8, stage S4): open a container into a protected sandbox, hand
// the copy to the system's registered handler, and close the plaintext window
// again. The feature's single genuine risk is that a readable copy must exist
// for the handler to read; this file is what makes that window small, known
// and closed.
//
// Three mechanisms end a reveal, in the order they are trusted:
//
//	1. hold-and-watch - the copy is removed once a handler that took an
//	   exclusive hold on it lets go. An optimisation for the media case, never
//	   the sole signal: stage S0's probe P3 measured that the packaged Notepad
//	   and Explorer's own zip view never lock the file at all, so a reveal
//	   driven only by this would delete a file that is still on screen.
//	2. the visible "remove it now" - load-bearing, because P3 also measured
//	   that a single-instance player's launched process exits inside 0.8 s
//	   while the file stays held, so the launched PID can never drive this.
//	3. the startup sweep - the only backstop for a handler that never locks,
//	   and the only remedy after a power loss.
//
// The sandbox root is %LOCALAPPDATA%\FileDO\reveal, verified by probe P2 to
// survive the Storage Sense run that deletes a same-aged file from %TEMP%
// together with its directory: nothing else will tidy a leftover up for us,
// which is why mechanism 3 exists.

// fdsecRevealDirPrefix marks a directory as a reveal sandbox. The sweep
// removes what carries it and nothing else, so an unrelated directory that
// ever appears under the root is left alone rather than deleted.
const fdsecRevealDirPrefix = "rv-"

// fdsecRevealLockSuffix names the file a live reveal holds open exclusively -
// `<sandbox>.lock`, a sibling of the sandbox rather than a file inside it, so
// it can be taken before the sandbox exists. A second FileDO starting
// mid-reveal then sweeps the leftovers and steps around the live one, with no
// window in which the sandbox is visible but unclaimed.
const fdsecRevealLockSuffix = ".lock"

// Lifetime tuning. These are the shape of the wait, not the contract:
//   - a handler gets this long to take its hold before hold-and-watch decides
//     it never will (P3 measured a media player taking it in 0.01 s);
//   - a hold counts only once it has lasted the minimum without a break. G3's
//     check 6.2 (2026-09-24) caught the packaged Notepad, started cold,
//     holding the copy for 150-200 ms while it read it - long enough for one
//     poll to see - and the reveal took that read for a player letting go and
//     deleted a copy that was open on screen. The same run measured a media
//     player holding continuously from 1.1 s for as long as it was open, and
//     Explorer's zip view never holding at all; the minimum sits ten times
//     above the longest read and far below any real playback;
//   - once the hold is released it must stay released for the settle window,
//     so a player that closes and reopens the file between frames does not
//     lose it (P3 measured a release visible 0.12 s after the holder ended).
const (
	fdsecRevealAcquireWait = 10 * time.Second
	fdsecRevealHoldMin     = 2 * time.Second
	fdsecRevealSettle      = 3 * time.Second
	fdsecRevealPoll        = 200 * time.Millisecond
)

// fdsecNeverLaunch is invariant 7 made concrete: an executable or script
// recovered from a container is extracted and its location shown, never
// handed to the shell. The list is deliberately wider than "what Windows
// executes" - a type that only some installations run is still refused,
// because a refusal costs the user one manual double-click and a wrong
// launch costs them the machine.
//
// It covers at least Outlook's Level-1 blocked attachment types plus the
// interpreters a machine may have installed (FDSEC-08): a sealed invoice.py on
// a machine with Python is executed by ShellExecute "open", and the Mark of
// the Web does not stop py.exe. One table; TestRevealNeverLaunchTable holds a
// row per entry.
var fdsecNeverLaunch = map[string]bool{
	// Windows executables, installers and shell objects.
	".exe": true, ".com": true, ".scr": true, ".pif": true, ".cpl": true,
	".bat": true, ".cmd": true, ".msi": true, ".msp": true, ".mst": true,
	".msu": true, ".msc": true, ".reg": true, ".inf": true, ".ins": true,
	".isp": true, ".lnk": true, ".url": true, ".scf": true, ".shb": true,
	".shs": true, ".sct": true, ".hta": true, ".chm": true, ".hlp": true,
	".application": true, ".appref-ms": true, ".gadget": true, ".diagcab": true,
	".msix": true, ".msixbundle": true, ".appx": true, ".appxbundle": true,
	".appinstaller": true, ".wsb": true, ".website": true, ".jnlp": true,
	".library-ms": true, ".search-ms": true, ".searchconnector-ms": true,
	".settingcontent-ms": true, ".theme": true, ".themepack": true,
	".cer": true, ".crt": true, ".der": true, ".xll": true, ".xbap": true,
	".vsmacros": true, ".mcf": true, ".cnt": true, ".grp": true, ".prf": true,
	".crx": true, ".xnk": true, ".mmc": true,
	// The rest of Outlook's Level-1 list (AUD-09-F2): shell deep links, BGInfo
	// and printer-restore files, data links, Access shortcuts, web archives
	// and components, project and package files. .tmp, .pst and .cab are
	// refused too, because Level-1 lists them and a refusal is cheap.
	".apk": true, ".app": true, ".appcontent-ms": true, ".asp": true,
	".aspx": true, ".asx": true, ".bas": true, ".bgi": true, ".cab": true,
	".fxp": true, ".hpj": true, ".htc": true, ".its": true, ".mad": true,
	".mag": true, ".mau": true, ".mht": true, ".mhtml": true, ".osd": true,
	".printerexport": true, ".pst": true, ".tmp": true, ".udl": true,
	".vbp": true, ".vsw": true, ".webpnp": true,
	// Script hosts.
	".vbs": true, ".vbe": true, ".vb": true, ".js": true, ".jse": true,
	".wsf": true, ".wsh": true, ".ws": true, ".wsc": true,
	".ps1": true, ".ps1xml": true, ".ps2": true, ".ps2xml": true,
	".psc1": true, ".psc2": true, ".psm1": true, ".psd1": true,
	".mshxml": true, ".msh": true, ".msh1": true, ".msh2": true,
	".msh1xml": true, ".msh2xml": true,
	".cdxml": true, ".pssc": true, ".psdm1": true,
	// Interpreters a machine may have installed.
	".py": true, ".pyw": true, ".pyz": true, ".pyzw": true, ".pyc": true,
	".pyo": true, ".pl": true, ".rb": true, ".rbw": true, ".tcl": true,
	".jar": true, ".class": true, ".php": true, ".lua": true,
	// Office databases and add-ins that run code when opened.
	".ade": true, ".adp": true, ".mda": true, ".mdb": true, ".mde": true,
	".mdt": true, ".mdw": true, ".mdz": true, ".accda": true, ".accdb": true,
	".accde": true, ".accdr": true, ".accdu": true, ".accdt": true,
	".mam": true, ".maq": true, ".mar": true, ".mas": true, ".maf": true,
	".mat": true, ".mav": true, ".maw": true, ".ops": true, ".pcd": true,
	".plg": true, ".prg": true, ".csh": true, ".ksh": true, ".sh": true,
	// Disk images mount and auto-run their contents.
	".iso": true, ".img": true, ".vhd": true, ".vhdx": true,
}

// fdsecRevealRootEnv relocates the sandbox root. It exists so the test suite
// does not scatter sandboxes through the developer's real profile, and it
// weakens nothing: wherever the root is put, the per-reveal directory is still
// created with the access list of fdsecSandboxCreate, so a root someone points
// at a shared directory still yields a copy only this user can read.
const fdsecRevealRootEnv = "FILEDO_FDSEC_REVEAL_ROOT"

// fdsecRevealRoot is the sandbox root of spec 8.1. os.UserCacheDir is
// %LOCALAPPDATA% on Windows, which is the directory probe P2 measured
// surviving the Storage Sense run that deleted a same-aged file from %TEMP%.
func fdsecRevealRoot() (string, error) {
	if r := os.Getenv(fdsecRevealRootEnv); r != "" {
		return r, nil
	}
	base, err := os.UserCacheDir()
	if err != nil {
		return "", fmt.Errorf("cannot locate the local application data directory: %w", err)
	}
	return filepath.Join(base, "FileDO", "reveal"), nil
}

// fdsecSandboxName turns the sealed true name into a name that is safe to
// create inside the sandbox and safe to classify by extension. A container
// arrives from anywhere and its metadata is attacker-controlled the moment
// somebody else made it, so every rule here is refused rather than sanitised:
// a silent rename would hide what the container was trying to do, and it is
// the *user* who needs to see that their file is not what it claims.
func fdsecSandboxName(trueName string) (string, error) {
	return fdsecSandboxNameFor(trueName, fdsecUseReveal)
}

// fdsecSandboxNameFor is fdsecSandboxName for either sandbox: a reveal and an
// `unsecure start` screen the sealed name the same way and differ only in the
// way out the refusal points at (use).
//
// Two questions, kept apart (FDSEC-FORMAT 1.4 section 20). Is the name one the
// format accepts - no separator, no stream, no device name, no trailing dot or
// space, no control character? A "no" is damage, as before, and the sandbox's
// escape and collision screening is exactly as strict as it was. Can this
// destination create it? The four characters U+0022 U+003C U+003E U+007C and a
// name over 255 UTF-16 units are valid sealed names that Windows cannot make
// into a file: that is a destination failure (exit 5, nothing written), not a
// damaged container, and the refusal names the rule, never the name.
func fdsecSandboxNameFor(trueName string, use fdsecNameUse) (string, error) {
	if err := fdsec.ValidateName(trueName); err != nil {
		// The name itself is deliberately not echoed: it is sealed metadata,
		// and this error reaches history.json, which outlives the reveal.
		return "", fmt.Errorf("%w: the container's sealed name %v, and is refused. The container may have been built to make a reveal write or launch something other than what it claims", fdsec.ErrDamaged, err)
	}
	// A name the format allows and no file system here can create can only
	// fail at the rename, and that failure used to carry it into history.json
	// and the event file (FDSEC-06). It is refused here, unnamed. The limit
	// lives where the name becomes a file name, not in the format core, so
	// every container the contract allows keeps opening.
	if err := fdsecDestinationNameCheck(trueName, use); err != nil {
		return "", err
	}
	return trueName, nil
}

// fdsecReveal is the target-first `reveal` handler.
func fdsecReveal(path string, args []string, hl *HistoryLogger) error {
	o, err := parseFdsecArgs(args, "reveal")
	if err != nil {
		return err
	}
	if o.rw {
		fmt.Printf("-rw is not a writable sandbox: the sandbox copy is always read-only.\n")
		fmt.Printf("Restoring to an ordinary file you own instead (the same thing `unsecure` does).\n\n")
		// Both spellings, which the parser accepts alike (FDSEC-13).
		return fdsecUnsecure(path, fdsecArgsWithout(fdsecArgsWithout(args, "-rw"), "rw"), hl)
	}

	if isDryRun() {
		if err := fdsecScreenContainer(path, "reveal"); err != nil {
			return err
		}
		fi, err := os.Stat(path)
		if err != nil {
			return err
		}
		runNumber("plannedFiles", int64(1))
		runNumber("containerBytes", fi.Size())
		runSetData(map[string]interface{}{
			"dryRun":       true,
			"container":    path,
			"keep":         o.keep,
			"undoFeasible": false,
			"undoStorage":  "none",
		})
		fmt.Printf("Dry run (reveal): would open %s (%s) in temporary sandbox; nothing created.\n",
			path, formatBytes(uint64(fi.Size())))
		return nil
	}

	if jsonOutputMode && !o.rw && !machineStopChannel && os.Getenv("FILEDO_FDSEC_NO_LAUNCH") != "1" {
		return wrapInteractiveRefusal(usagef("reveal waits for an interactive session; pass --stop-file <path> to control when the revealed copy is removed"))
	}

	if err := fdsecScreenContainer(path, "reveal"); err != nil {
		return err
	}
	fi, err := os.Stat(path)
	if err != nil {
		return err
	}

	root, err := fdsecRevealRoot()
	if err != nil {
		return err
	}
	if err := os.MkdirAll(root, 0o700); err != nil {
		return err
	}

	// The free-space check of spec 8, before a byte is written and before the
	// credential is even asked. The original's real size is sealed and cannot
	// be known this early, so the check uses the container's size, which is a
	// strict upper bound on it - padding and tags only ever add. The refusal
	// therefore carries a number that is never too small.
	if free, ferr := fdsecFreeSpaceFor(root); ferr == nil && free < fi.Size() {
		return withReason(fmt.Errorf("not enough free space for the reveal: %s free at %s, the container is %s and the original cannot be larger",
			formatBytes(uint64(free)), root, formatBytes(uint64(fi.Size()))), reasonContainerInsufficientSpace,
			map[string]interface{}{"freeBytes": free, "neededBytes": fi.Size()})
	}

	cred, err := resolveFdsecOpenCredential(o, path)
	if err != nil {
		return err
	}

	// The live-reveal lock comes first, before the sandbox directory exists at
	// all. It is a sibling of the directory rather than a file inside it, and
	// that ordering is the whole point: if the directory were created first,
	// another FileDO starting in the gap before the lock was taken would find
	// a sandbox with no lock, call it a leftover, and delete a reveal that is
	// about to be used.
	stem := fdsecRevealDirPrefix + fdsecRandomName()
	dir := filepath.Join(root, stem)
	lockPath := dir + fdsecRevealLockSuffix
	lock, lerr := fdsecHoldLock(lockPath)
	if lerr == nil {
		defer func() {
			lock.Close()
			os.Remove(lockPath)
		}()
	}

	if err := fdsecSandboxCreate(dir); err != nil {
		return fmt.Errorf("cannot create the reveal sandbox %s: %w", dir, err)
	}
	keep := false
	defer func() {
		if !keep {
			fdsecTryRemoveSandbox(dir)
		}
	}()
	// Force exit only. A graceful stop - Ctrl+C, or the GUI's "remove the copy
	// now" - is observed by the reveal itself: the unpack ends at a chunk
	// boundary, nothing is marked or launched, and the defer above removes the
	// sandbox once nothing in it is open. The old cleanup ran concurrently
	// with the reveal, made the still-open temporary file read-only, and the
	// untrusted mark then failed to write - so the copy was launched without
	// it (FDSEC-02).
	removeCleanup := globalInterruptHandler.AddCleanup(func() {
		if globalInterruptHandler.IsForceExit() {
			fdsecTryRemoveSandbox(dir)
		}
	})
	defer removeCleanup()

	src, err := os.Open(path)
	if err != nil {
		return err
	}
	defer src.Close()
	hl.SetResult("container", path)

	// Unpack to a temporary name inside the sandbox and rename into place
	// once every chunk and the final digest have verified (invariant 3): an
	// interrupted reveal must not leave something that looks complete.
	tmp, err := os.CreateTemp(dir, ".fdsec-reveal-*")
	if err != nil {
		return err
	}
	tmpPath := tmp.Name()
	defer func() {
		tmp.Close()
		os.Remove(tmpPath)
	}()

	// The sealed name always becomes the copy's name here, so it is checked
	// against the destination before the first chunk is written
	// (FDSEC-BEHAVIOUR 1.6 section 18): a refusal leaves the sandbox empty.
	meta, err := fdsec.Unpack(tmp, src, cred, newFdsecTracker("reveal", fi.Size()), fdsecStreamStop(),
		fdsecNameGate(fdsecUseReveal, true))
	if fdsecStopped(err) {
		fmt.Printf("%sStopped: nothing was revealed.\n", fdsecEndProgress())
		return errFdsecStopped
	}
	if errors.Is(err, fdsec.ErrTreeContainer) {
		// A directory container has no single file to hand to a registered
		// application, whatever its entry count (SP-0009 R7); nothing was
		// written, and the deferred cleanup removes the empty sandbox.
		return usagef("%s holds a folder, and reveal opens exactly one file with its registered application. Restore the folder instead: filedo %s unsecure [here | to <dest>]", path, path)
	}
	if err != nil {
		return err
	}
	if err := callstat.Sync("flush.file", tmp); err != nil {
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}

	if runStopRequested() {
		fmt.Printf("%sStopped: nothing was revealed.\n", fdsecEndProgress())
		return errFdsecStopped
	}

	name, err := fdsecSandboxName(meta.Name)
	if err != nil {
		return err
	}
	copyPath := filepath.Join(dir, name)
	if err := renameNoReplace(tmpPath, copyPath); err != nil {
		// Screened: the destination is the sealed name (FDSEC-06).
		return fdsecScreenEventError(fdsecRenameError(err))
	}
	fdsecRestoreTimes(copyPath, meta)

	// Mark the copy as untrusted-origin before it is sealed read-only, so the
	// platform's own protections stay switched on for it. A copy whose mark
	// could not be written is kept for the user to inspect and is never
	// handed to the shell (FDSEC-02 requirement 5): the mark is what keeps
	// Office's Protected View and SmartScreen switched on for it.
	markErr := fdsecMarkUntrusted(copyPath)
	if markErr != nil {
		fmt.Printf("Note: could not mark the copy as untrusted-origin (%v)\n", markErr)
	}
	// No writable sandbox (spec 8.4): the copy is read-only, so there is no
	// write-back logic that could lose an edit, because there is no edit.
	if cerr := os.Chmod(copyPath, 0o444); cerr != nil {
		fmt.Printf("Note: could not make the copy read-only (%v)\n", cerr)
	}

	fmt.Printf("%sRevealed %s -> %s (%s)\n", fdsecEndProgress(), path, copyPath, formatBytes(uint64(meta.Size)))
	// The sandbox directory, never the copy's name. The true name is sealed
	// metadata (Q3) and history.json is a permanent file on the user's disk:
	// writing the name there would leak, for good, the one thing the
	// container exists to hide - and it would outlive the reveal that showed
	// it on screen for a minute. The screen is the user asking; the log file
	// is not.
	runArtifact("sandbox", dir)
	runNumber("containerBytes", fi.Size())
	runNumber("revealedBytes", meta.Size)
	runSetData(map[string]interface{}{
		"sandboxPath":    dir,
		"sandboxStatus":  "open",
		"launched":       false,
		"keep":           o.keep,
		"containerBytes": fi.Size(),
		"revealedBytes":  meta.Size,
	})
	hl.SetResult("revealed", dir)

	ext := strings.ToLower(filepath.Ext(name))
	if fdsecNeverLaunch[ext] {
		// Invariant 7. Extracted, located, and not launched - and kept,
		// because deleting it the instant we refuse to open it would leave
		// the user with nothing to act on.
		keep = true
		fmt.Printf("\n%s is an executable or script type. It is NOT launched (safety invariant 7).\n", ext)
		fmt.Printf("It is here, read-only, for you to inspect:\n  %s\n", copyPath)
		fmt.Printf("The next FileDO start removes it.\n")
		runSetData(map[string]interface{}{
			"sandboxStatus": "refused-executable",
			"launched":      false,
			"keep":          true,
		})
		hl.SetResult("launched", "refused-executable")
		return nil
	}

	if markErr != nil {
		keep = true
		fmt.Printf("\nThe copy could not be marked as untrusted-origin, so it is NOT launched.\n")
		fmt.Printf("It is here, read-only, for you to open yourself:\n  %s\n", copyPath)
		fmt.Printf("The next FileDO start removes it.\n")
		runSetData(map[string]interface{}{
			"sandboxStatus": "refused-unmarked",
			"launched":      false,
			"keep":          true,
		})
		hl.SetResult("launched", "refused-unmarked")
		return nil
	}

	// Nothing is launched after a stop (FDSEC-02).
	if runStopRequested() {
		fmt.Printf("Stopped: the copy was not handed to any program.\n")
		runSetData(map[string]interface{}{
			"sandboxStatus": "closed",
			"launched":      false,
		})
		return errFdsecStopped
	}

	if o.keep {
		keep = true
		fmt.Printf("\n-keep: the copy is left in place and the next FileDO start removes it.\n")
		fmt.Printf("  %s\n", copyPath)
		hl.SetResult("lifetime", "keep")
		if lerr == nil {
			lock.Close()
		}
	}

	if lerr := fdsecLaunchCopy(copyPath); lerr != nil {
		fmt.Printf("Could not hand the copy to a registered handler (%v).\n", lerr)
		fmt.Printf("It is here, read-only:\n  %s\n", copyPath)
		if !o.keep {
			keep = true
			fmt.Printf("The next FileDO start removes it.\n")
		}
		runSetData(map[string]interface{}{
			"sandboxStatus": "launch-failed",
			"launched":      false,
			"keep":          true,
		})
		return nil
	}
	// Whether a launch happened, not what was launched: the extension is part
	// of the sealed true name and belongs on screen, not in a permanent log.
	runData("launched", true)
	hl.SetResult("launched", true)

	if o.keep {
		runData("sandboxStatus", "kept")
		return nil
	}
	reason := fdsecAwaitDone(copyPath)
	fdsecCloseReveal(dir, copyPath)
	runSetData(map[string]interface{}{
		"sandboxStatus": "closed",
		"closeReason":   reason,
	})
	if runStopRequested() {
		currentRun.mu.Lock()
		currentRun.revealClosed = true
		currentRun.mu.Unlock()
	}
	fmt.Printf("\nReveal closed (%s).\n", reason)
	return nil
}

// fdsecLaunchEnvOff is the test seam for the one step of a reveal that cannot
// run inside a test suite: handing the copy to the machine's real registered
// handler would open real windows on the developer's desktop and leave them
// there. Everything else - the sandbox, the access list, the read-only copy,
// the executable refusal and all three lifetime mechanisms - is exercised for
// real; only the hand-off is suppressed, and it says so when it is.
const fdsecLaunchEnvOff = "FILEDO_FDSEC_NO_LAUNCH"

func fdsecLaunchCopy(path string) error {
	if os.Getenv(fdsecLaunchEnvOff) == "1" {
		fmt.Printf("Handler launch suppressed by %s=1.\n", fdsecLaunchEnvOff)
		return nil
	}
	return fdsecLaunch(path)
}

// fdsecAwaitDone runs mechanisms 1 and 2 against each other and returns, as
// the words the closing line gives, whichever says the reveal is over first.
// It only decides when; fdsecCloseReveal is what actually closes the window.
//
// Mechanism 2 - the visible "remove it now" - has two shapes, and which one
// exists is a property of who started this process. A console gets the Enter
// prompt. A caller that gave --stop-file (the GUI, SP-0005 S6) gets the same
// mechanism over a machine channel: the stop file is the button, the global
// interrupt handler is what notices it, and the caller's cleanup removes the
// sandbox. Without either, there is nobody to ask, and only then does
// hold-and-watch decide alone.
func fdsecAwaitDone(copyPath string) string {
	const (
		letGo  = "the handler let go of it"
		saidSo = "you said so"
	)
	watch := make(chan bool, 1)
	go func() { watch <- fdsecHoldAndWatch(copyPath) }()

	asked := globalInterruptHandler.Context().Done()

	// The machine channel is asked first, before the console. The shell starts
	// this process with no window but does not redirect stdin, so stdin is a
	// hidden console that nobody can type into - G3's check 6.3 step 5
	// (2026-09-24) saw the window's run log tell the user to press Enter.
	if machineStopChannel {
		// The GUI's own window is the visible "remove it now", so a handler
		// that never locks the file must not end the reveal on a timer: the
		// copy stays until the shell says it is done, exactly as it would
		// stay until Enter on a console.
		fmt.Printf("\nWhen you are done with it, use \"remove the copy now\" in the window that started this.\n")
		fmt.Printf("  %s\n", copyPath)
		for {
			select {
			case <-asked:
				return saidSo
			case held := <-watch:
				if !held {
					continue
				}
				return letGo
			}
		}
	}

	if !term.IsTerminal(int(os.Stdin.Fd())) {
		// No console and no machine channel - a batch run, or output
		// redirected by something that offers no way back. Mechanism 2 does
		// not exist here, so hold-and-watch decides alone.
		if <-watch {
			return letGo
		}
		return "no handler ever held it, and there is no console to ask"
	}

	done := make(chan struct{})
	go func() {
		fmt.Printf("\nWhen you are done with it, press Enter to remove the copy.\n")
		fmt.Printf("  %s\n", copyPath)
		_, _ = readConsoleLine()
		close(done)
	}()

	for {
		select {
		case <-done:
			return saidSo
		case <-asked:
			return saidSo
		case held := <-watch:
			if !held {
				// Nobody ever took a hold - S0's P3 measured two such
				// handlers, with the file open and visible. Mechanism 1 is
				// blind here, so it steps aside and the prompt decides.
				continue
			}
			return letGo
		}
	}
}

// fdsecCloseReveal removes the sandbox at the end of a reveal and returns only
// once it is gone. G3's check 6.3 (2026-09-24) found why it cannot simply
// remove and report: a media player holds its file without delete sharing, so
// "remove it now" pressed while the player is still open cannot be honoured -
// the removal failed silently, the run said the reveal was closed with the
// copy still on disk, and its read-only mark had already been stripped. So a
// copy that cannot go yet keeps its mark, the user is told what is holding it,
// and the removal is retried the moment the handler lets go. A run ended in
// the meantime drops its lock, and the next start's sweep takes the copy.
func fdsecCloseReveal(dir, copyPath string) {
	if fdsecTryRemoveSandbox(dir) {
		return
	}
	fmt.Printf("\nThe copy is still open in another program, which does not allow it to be deleted while it is open.\n")
	fmt.Printf("Close it there and the copy is removed at once. If this run is ended first, the next FileDO start removes it.\n")
	for {
		time.Sleep(fdsecRevealPoll)
		if fdsecIsHeld(copyPath) {
			continue
		}
		if fdsecTryRemoveSandbox(dir) {
			return
		}
	}
}

// fdsecTryRemoveSandbox removes a sandbox and reports whether it is gone.
// Whatever it could not remove - a file another program holds without delete
// sharing - gets its read-only mark back, because a copy that outlives its
// removal must not also outlive spec 8.4.
func fdsecTryRemoveSandbox(dir string) bool {
	fdsecRemoveSandbox(dir)
	if _, err := os.Stat(dir); os.IsNotExist(err) {
		return true
	}
	fdsecChmodFiles(dir, 0o444)
	return false
}

// fdsecChmodFiles sets or clears the read-only mark on every file of a sandbox,
// sub-folders included (extracted entries keep their tree). WalkDir does not
// follow a link.
func fdsecChmodFiles(dir string, mode os.FileMode) {
	_ = filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err == nil && d.Type().IsRegular() {
			_ = os.Chmod(p, mode)
		}
		return nil
	})
}

// fdsecHoldAndWatch is mechanism 1. It reports true only for a hold it
// actually saw taken, kept, and then released: a handler that never locks the
// file - S0's P3 measured the packaged Notepad and Explorer's zip view doing
// exactly that - returns false instead, because deleting a file that is open
// on screen is worse than waiting for the user or for the next start's sweep.
func fdsecHoldAndWatch(path string) bool {
	if !fdsecAwaitSustainedHold(path) {
		return false
	}
	// Held. Now wait for it to be let go - and to stay let go for the settle
	// window, so a handler that closes and reopens the file between tracks
	// does not lose it.
	for {
		if fdsecIsHeld(path) {
			time.Sleep(fdsecRevealPoll)
			continue
		}
		settled := true
		for until := time.Now().Add(fdsecRevealSettle); time.Now().Before(until); {
			time.Sleep(fdsecRevealPoll)
			if fdsecIsHeld(path) {
				settled = false
				break
			}
		}
		if settled {
			return true
		}
	}
}

// fdsecAwaitSustainedHold waits for a handler to hold the copy for
// fdsecRevealHoldMin without a break. A shorter hold is a read-and-close
// handler reading the file - the handler that then lets go of it while it is
// still on screen - and is forgotten, so only a hold that starts inside the
// acquire window and lasts is taken as a player's.
func fdsecAwaitSustainedHold(path string) bool {
	deadline := time.Now().Add(fdsecRevealAcquireWait)
	var since time.Time
	for {
		if fdsecIsHeld(path) {
			if since.IsZero() {
				since = time.Now()
			}
			if time.Since(since) >= fdsecRevealHoldMin {
				return true
			}
		} else {
			since = time.Time{}
			if time.Now().After(deadline) {
				return false
			}
		}
		time.Sleep(fdsecRevealPoll)
	}
}

// fdsecRemoveSandbox removes a reveal sandbox and everything in it. The copy
// is read-only by design, so the attributes come off first.
func fdsecRemoveSandbox(dir string) {
	fdsecChmodFiles(dir, 0o666)
	_ = os.RemoveAll(dir)
}

// fdsecSweepReveals is mechanism 3, and it is the only remedy for the two
// cases nothing else covers: a handler that never locks the copy, and a power
// loss while one exists. It runs at every FileDO start, before anything else,
// and it is safe to fail - a sandbox it cannot remove is reported and skipped,
// because a locked leftover must never stop an ordinary `filedo device C:
// info` from running.
func fdsecSweepReveals() {
	root, err := fdsecRevealRoot()
	if err != nil {
		return
	}
	entries, err := os.ReadDir(root)
	if err != nil {
		return // no root, nothing ever revealed - the common case, silently
	}
	for _, e := range entries {
		kind, ours := fdsecSandboxKind(e.Name())
		if !ours {
			continue
		}
		// An orphaned lock whose sandbox is already gone: the run that held
		// it died between removing its directory and removing this.
		if !e.IsDir() {
			if !strings.HasSuffix(e.Name(), fdsecRevealLockSuffix) {
				continue
			}
			p := filepath.Join(root, e.Name())
			if !fdsecIsHeld(p) {
				if _, serr := os.Stat(strings.TrimSuffix(p, fdsecRevealLockSuffix)); os.IsNotExist(serr) {
					os.Remove(p)
				}
			}
			continue
		}
		dir := filepath.Join(root, e.Name())
		// A sandbox whose lock is held belongs to a run happening right now,
		// in another FileDO. Stepping around it is the whole reason the lock
		// exists.
		if fdsecIsHeld(dir + fdsecRevealLockSuffix) {
			continue
		}
		gone := fdsecTryRemoveSandbox(dir)
		os.Remove(dir + fdsecRevealLockSuffix)
		if !gone {
			fmt.Printf("Note: a leftover %s could not be removed and stays for the next start: %s\n", kind, dir)
			continue
		}
		fmt.Printf("Removed a leftover %s: %s\n", kind, dir)
	}
}

// fdsecSandboxKind names the mechanism a directory under the root belongs to,
// and reports whether it belongs to FileDO at all. The sweep removes what
// carries one of the two prefixes and nothing else, so an unrelated directory
// that ever appears under the root is left alone rather than deleted.
//
// The two prefixes stay distinct on purpose (SP-0008 4.1): a rv- copy is
// read-only, marked untrusted-origin and never an executable, a us- copy is
// none of those, and a person reading a directory listing - or a message from
// this sweep - should be able to tell which contract a leftover was made
// under without opening it.
func fdsecSandboxKind(name string) (string, bool) {
	switch {
	case strings.HasPrefix(name, fdsecRevealDirPrefix):
		return "reveal", true
	case strings.HasPrefix(name, fdsecStartDirPrefix):
		return "unsecure-start copy", true
	case strings.HasPrefix(name, fdsecExtractDirPrefix):
		return "extracted-entries copy", true
	}
	return "", false
}

// fdsecArgsWithout drops one flag from an argument list, so -rw can be
// forwarded to the restore path without it.
func fdsecArgsWithout(args []string, flag string) []string {
	out := make([]string, 0, len(args))
	for _, a := range args {
		if strings.EqualFold(a, flag) {
			continue
		}
		out = append(out, a)
	}
	return out
}
