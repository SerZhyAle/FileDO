package main

import (
	"errors"
	"flag"
	"fmt"
	"os"
	"strconv"
	"strings"
)

// handleErrorWithUserMessage handles errors with user-friendly messages
// and returns true if the error was handled
func handleErrorWithUserMessage(err error, path string, historyLogger *HistoryLogger) bool {
	if err == nil {
		return false
	}
	if errors.Is(err, errRunStopped) {
		return true
	}

	historyLogger.SetError(err)
	errMsg := err.Error()

	// Handle common error patterns with user-friendly messages
	if strings.Contains(errMsg, "device") && strings.Contains(errMsg, "does not exist") {
		fmt.Fprintf(os.Stderr, "Error: Device \"%s\" does not exist.\n", path)
		return true
	} else if strings.Contains(errMsg, "file") && strings.Contains(errMsg, "not found") ||
		strings.Contains(errMsg, "system cannot find the file") {
		fmt.Fprintf(os.Stderr, "Error: File \"%s\" does not exist or is not accessible.\n", path)
		return true
	} else if strings.Contains(errMsg, "folder") && strings.Contains(errMsg, "not found") ||
		strings.Contains(errMsg, "directory") && strings.Contains(errMsg, "not found") ||
		strings.Contains(errMsg, "system cannot find the path") {
		fmt.Fprintf(os.Stderr, "Error: Folder \"%s\" does not exist or is not accessible.\n", path)
		return true
	} else if strings.Contains(errMsg, "network") && strings.Contains(errMsg, "not accessible") {
		fmt.Fprintf(os.Stderr, "Error: Network path \"%s\" is not accessible.\n", path)
		return true
	}

	// Default error handling
	fmt.Fprintf(os.Stderr, "Error: %s\n", formatCLIError(err))
	return true
}

// reportOpError is the one place an operation's error becomes all three of the
// things it has always meant: the sentence the user reads, the history entry,
// and the verdict this run ends on (CLI-EVENT-STREAM rules 10 and 11).
//
// The third was missing. Every branch below used to read "if the message was
// handled, carry on", and carrying on meant falling through to SetSuccess and
// exiting 0 - so a check that failed and a check that passed were the same
// thing to the shell, to release.ps1 and to any script. That is the finding
// the contract alignment recorded as T2, and this function is its fix: an
// error ends the branch, and outcome.go turns it into a code.
func reportOpError(err error, path string, historyLogger *HistoryLogger) {
	if err == nil {
		return
	}
	handleErrorWithUserMessage(err, path, historyLogger)
	historyLogger.SetError(err)
	runFailure(err)
}

// genericOperation resolves the positional operation word - the same compare
// the branches of runGenericCommand make - into the name this run reports
// under and whether the verb judges its target or merely acts on it. The
// difference is a `Passed` against a `Done` and nothing else (rule 10).
//
// It mirrors the branch order below, including the two words that are an
// alias of two different operations: `c` is clean, never copy, and `copy`
// with nothing to copy to is not a copy at all.
func canonicalGenericOp(opWord string, rest []string) (string, runKind) {
	switch strings.ToLower(opWord) {
	case "cln", "clean", "c":
		return "clean", runActs
	case "check-duplicates", "cd", "duplicate":
		return "check-duplicates", runJudges
	case "speed":
		return "speed", runActs
	case "fill", "f":
		if len(rest) >= 1 {
			third := strings.ToLower(rest[0])
			if third == "verify" || third == "v" {
				return "fill-verify", runJudges
			}
		}
		return "fill", runActs
	case "test":
		return "test", runJudges
	case "probe":
		return "probe", runJudges
	case "recover", "repair":
		return "recover", runActs
	case "copy", "cp":
		if len(rest) >= 1 {
			return "copy", runActs
		}
		return "info", runActs
	case "wipe", "w":
		return "wipe", runActs
	default:
		return "info", runActs
	}
}

func genericOperation(cmd *flag.FlagSet) (string, runKind) {
	if cmd.NArg() < 2 {
		return "info", runActs
	}
	return canonicalGenericOp(cmd.Arg(1), cmd.Args()[2:])
}

// isOperationWord reports whether a word after a target is one the branches of
// runGenericCommand act on - an operation, a word that means info, or the
// history switch NewHistoryLogger reads. Anything else used to fall through to
// info and end Done, exit 0, so a misspelt `wipe` or `test` in a script read
// as a success (AUD-29-F3).
func isInfoOptionToken(word string) bool {
	key, _, _ := splitFlagToken(word)
	switch key {
	case "--hash", "-hash", "--checksum", "-checksum",
		"--text", "-text", "--text-info", "-text-info",
		"--acl", "-acl", "--also", "-also":
		return true
	}
	return false
}

func isOperationWord(word string) bool {
	if isInfoOptionToken(word) {
		return true
	}
	switch strings.ToLower(word) {
	case "cln", "clean", "c",
		"check-duplicates", "cd", "duplicate",
		"speed", "fill", "f", "test", "probe", "recover", "repair",
		"copy", "cp", "wipe", "w",
		"info", "i", "short", "s", "health",
		"nohist", "no_history":
		return true
	}
	return false
}

// printRedirectCleanNote says where a system-drive clean is looking.
func printRedirectCleanNote(dir string) {
	fmt.Printf("System drive: FileDO writes its test files to %s, so clean looks there.\n", dir)
}

// redirectSystemDrive redirects the system drive to the user's temp directory
// for write operations, with confirmation. "The system drive" is decided by
// isSystemVolumeRoot, which recognises every spelling of the root of the
// volume holding Windows (CLI-18). With no answer to read - the GUI closes
// the child's stdin - the prompt takes its default, which is the redirect.
func redirectSystemDrive(path string) (string, error) {
	if isSystemVolumeRoot(path) {
		// Check if redirection is disabled by environment variable
		if os.Getenv("FILEDO_DISABLE_REDIRECT") == "1" {
			decoratedf("⚠️  System drive redirection disabled by FILEDO_DISABLE_REDIRECT=1\n")
			fmt.Printf("   WARNING: Writing directly to the system drive - use with caution!\n")
			return path, nil
		}

		// Create subdirectory for FileDO operations
		fileDoTempDir := systemDriveRedirectDir()

		// Show warning and ask for confirmation
		decoratedf("⚠️  WARNING: Write operation requested on the system drive (%s)\n", path)
		fmt.Printf("   For safety, redirecting to temporary directory:\n")
		fmt.Printf("   %s\n\n", fileDoTempDir)
		fmt.Printf("   This protects your system from potential issues during testing.\n")
		fmt.Printf("   Test files will be created in this safe location instead.\n\n")

		var response string
		// Check for auto-confirm environment variable for testing
		if os.Getenv("FILEDO_AUTO_CONFIRM") == "1" {
			fmt.Printf("Auto-confirming redirection (FILEDO_AUTO_CONFIRM=1)\n")
			response = "y"
		} else if jsonOutputMode {
			return "", refuseInteractivePrompt("writing to the system drive requires confirming redirection to "+fileDoTempDir, "FILEDO_AUTO_CONFIRM=1")
		} else {
			fmt.Printf("Continue with redirection? (Y/n): ")
			fmt.Scanln(&response)
		}
		response = strings.TrimSpace(strings.ToLower(response))

		// Default to Yes if empty input or 'y'
		if response == "" || response == "y" || response == "yes" {
			// Create the directory if it doesn't exist
			if err := os.MkdirAll(fileDoTempDir, 0755); err != nil {
				return "", fmt.Errorf("cannot create system-drive redirect %q: %w", fileDoTempDir, err)
			}
			decoratedf("✓ Using safe location: %s\n", fileDoTempDir)
			return fileDoTempDir, nil
		} else {
			decoratedf("⚠️  User chose to proceed with the system drive directly.\n")
			fmt.Printf("   WARNING: This may affect system stability or performance.\n")
			return path, nil
		}
	}
	return path, nil
}

// CommandType represents the command type
type CommandType int

const (
	CommandDevice CommandType = iota
	CommandFolder
	CommandNetwork
	CommandFile
)

// CommandHandler interface for command handlers
type CommandHandler interface {
	Info(path string, fullScan bool) (string, error)
	SpeedTest(path, size string, noDelete, shortFormat bool) error
	Fill(path, size string, autoDelete bool) error
	FillClean(path string, assumeYes bool) error
	FillVerify(path string) error
	Test(path string, autoDelete bool, maxFiles int) error
	Probe(path string, assumeYes bool, autoRepair bool) error
	CheckDuplicates(path string, args []string) error
	Copy(sourcePath, targetPath string) error
	Wipe(path string, args []string) error
}

// DeviceHandler implements CommandHandler for devices
type DeviceHandler struct{}

func (h DeviceHandler) Info(path string, fullScan bool) (string, error) {
	info, err := getDeviceInfo(path, fullScan)
	if err != nil {
		return "", err
	}
	if fullScan {
		return "", nil
	}
	return info.String(), nil
}

func (h DeviceHandler) SpeedTest(path, size string, noDelete, shortFormat bool) error {
	return runDeviceSpeedTest(path, size, noDelete, shortFormat)
}

func (h DeviceHandler) Fill(path, size string, autoDelete bool) error {
	return runDeviceFill(path, size, autoDelete)
}

func (h DeviceHandler) FillClean(path string, assumeYes bool) error {
	return runDeviceFillClean(path, assumeYes)
}

func (h DeviceHandler) FillVerify(path string) error {
	return runDeviceFillVerify(path)
}

func (h DeviceHandler) Test(path string, autoDelete bool, maxFiles int) error {
	return runDeviceTest(path, autoDelete, maxFiles)
}

func (h DeviceHandler) Probe(path string, assumeYes bool, autoRepair bool) error {
	return runDeviceProbeCheck(path, assumeYes, autoRepair)
}

func (h DeviceHandler) CheckDuplicates(path string, args []string) error {
	return runDeviceCheckDuplicates(path, args)
}

func (h DeviceHandler) Copy(sourcePath, targetPath string) error {
	// For device operations, delegate to handleCopyCommand. The device verb
	// means the whole drive: `D:` alone is D:'s current directory to Windows.
	return handleCopyCommand([]string{"copy", deviceRootPath(sourcePath), targetPath})
}

func (h DeviceHandler) Wipe(path string, args []string) error {
	// `device D: wipe` means D:\ - a root, and therefore always the strong
	// confirmation - never D:'s per-process current directory (WIPE-05).
	return handleWipeCommand(append([]string{deviceRootPath(path)}, args...))
}

// FolderHandler implements CommandHandler for folders
type FolderHandler struct{}

func (h FolderHandler) Info(path string, fullScan bool) (string, error) {
	info, err := getFolderInfo(path, fullScan)
	if err != nil {
		return "", err
	}
	return info.String(), nil
}

func (h FolderHandler) SpeedTest(path, size string, noDelete, shortFormat bool) error {
	return runFolderSpeedTest(path, size, noDelete, shortFormat)
}

func (h FolderHandler) Fill(path, size string, autoDelete bool) error {
	return runFolderFill(path, size, autoDelete)
}

func (h FolderHandler) FillClean(path string, assumeYes bool) error {
	return runFolderFillClean(path, assumeYes)
}

func (h FolderHandler) FillVerify(path string) error {
	return runCapacityFillVerify("Folder", path)
}

func (h FolderHandler) Test(path string, autoDelete bool, maxFiles int) error {
	return runFolderTest(path, autoDelete, maxFiles)
}

func (h FolderHandler) Probe(path string, assumeYes bool, autoRepair bool) error {
	return exitClassf(10, "probe requires a drive letter, not a folder path")
}

func (h FolderHandler) CheckDuplicates(path string, args []string) error {
	return runFolderCheckDuplicates(path, args)
}

func (h FolderHandler) Copy(sourcePath, targetPath string) error {
	// For folder operations, delegate to handleCopyCommand
	return handleCopyCommand([]string{"copy", sourcePath, targetPath})
}

func (h FolderHandler) Wipe(path string, args []string) error {
	return handleWipeCommand(append([]string{path}, args...))
}

// NetworkHandler implements CommandHandler for network
type NetworkHandler struct{}

func (h NetworkHandler) Info(path string, fullScan bool) (string, error) {
	info, err := getNetworkInfo(path, fullScan)
	if err != nil {
		return "", err
	}
	return info.String(), nil
}

func (h NetworkHandler) SpeedTest(path, size string, noDelete, shortFormat bool) error {
	return runNetworkSpeedTest(path, size, noDelete, shortFormat, nil)
}

func (h NetworkHandler) Fill(path, size string, autoDelete bool) error {
	return runNetworkFill(path, size, autoDelete, nil)
}

func (h NetworkHandler) FillClean(path string, assumeYes bool) error {
	return runNetworkFillClean(path, assumeYes, nil)
}

func (h NetworkHandler) FillVerify(path string) error {
	return runCapacityFillVerify("Network", path)
}

func (h NetworkHandler) Test(path string, autoDelete bool, maxFiles int) error {
	return runNetworkTest(path, autoDelete, maxFiles, nil)
}

func (h NetworkHandler) Probe(path string, assumeYes bool, autoRepair bool) error {
	return exitClassf(10, "probe is only supported for local drive letters (e.g. D:)")
}

func (h NetworkHandler) CheckDuplicates(path string, args []string) error {
	return runNetworkCheckDuplicates(path, args, nil)
}

func (h NetworkHandler) Copy(sourcePath, targetPath string) error {
	// For network operations, delegate to handleCopyCommand
	return handleCopyCommand([]string{"copy", sourcePath, targetPath})
}

func (h NetworkHandler) Wipe(path string, args []string) error {
	return handleWipeCommand(append([]string{path}, args...))
}

// FileHandler implements CommandHandler for files
type FileHandler struct{}

func (h FileHandler) Info(path string, fullScan bool) (string, error) {
	info, err := getFileInfo(path, fullScan)
	if err != nil {
		return "", err
	}
	return info.String(), nil
}

func (h FileHandler) SpeedTest(path, size string, noDelete, shortFormat bool) error {
	return exitClassf(10, "speed test is not supported for files")
}

func (h FileHandler) Fill(path, size string, autoDelete bool) error {
	return exitClassf(10, "fill operation is not supported for files")
}

func (h FileHandler) FillClean(path string, assumeYes bool) error {
	return exitClassf(10, "fill clean operation is not supported for files")
}

func (h FileHandler) FillVerify(path string) error {
	return exitClassf(10, "fill verify operation is not supported for files")
}

func (h FileHandler) Test(path string, autoDelete bool, maxFiles int) error {
	return exitClassf(10, "test operation is not supported for files")
}

func (h FileHandler) Probe(path string, assumeYes bool, autoRepair bool) error {
	return exitClassf(10, "probe is only supported for local drive letters (e.g. D:)")
}

func (h FileHandler) CheckDuplicates(path string, args []string) error {
	return exitClassf(10, "check-duplicates operation is not supported for individual files")
}

func (h FileHandler) Copy(sourcePath, targetPath string) error {
	// For individual files, delegate to handleCopyCommand
	return handleCopyCommand([]string{"copy", sourcePath, targetPath})
}

func (h FileHandler) Wipe(path string, args []string) error {
	// One file, overwritten in place and removed - the stronger meaning of
	// the word, and the one the Explorer group's "Wipe this file" invokes.
	// wipe_handler.go carries the confirmation and the caveat.
	return handleFileWipeCommand(path, args)
}

// getCommandHandler returns the appropriate command handler
func getCommandHandler(cmdType CommandType) CommandHandler {
	switch cmdType {
	case CommandDevice:
		return DeviceHandler{}
	case CommandFolder:
		return FolderHandler{}
	case CommandNetwork:
		return NetworkHandler{}
	case CommandFile:
		return FileHandler{}
	default:
		return nil
	}
}

// runGenericCommand generic function for executing commands
func runGenericCommand(cmd *flag.FlagSet, cmdType CommandType, args []string, historyLogger *HistoryLogger) {
	// The set defines no flags; "--" makes every word positional, so a target
	// that starts with a dash (a folder named -old) is a target and never a
	// parse error that exits past the result and the history (CLI-23).
	cmd.Parse(append([]string{"--"}, args...))
	if cmd.NArg() < 1 {
		beginRun(runActs, cmd.Name(), "", args)
		runFailure(exitClassf(10, "'%s' command requires a path argument", cmd.Name()))
		fmt.Fprintf(os.Stderr, "Error: '%s' command requires a path argument.\n", cmd.Name())
		return
	}

	path := cmd.Arg(0)

	// The run opens before the first thing that can end it, so that even a
	// target that does not exist produces a stream with a `result` on the end
	// of it (rule 10: a run that wrote no result has not said anything).
	operation, kind := genericOperation(cmd)
	beginRun(kind, operation, path, cmd.Args())

	cmdTypeName := map[CommandType]string{
		CommandDevice:  "device",
		CommandFolder:  "folder",
		CommandNetwork: "network",
		CommandFile:    "file",
	}[cmdType]
	historyLogger.SetTargetKind(cmdTypeName)

	// First check if the path exists (for folders, files and network paths)
	var statErr error
	// A drive that is there may refuse to open (locked, no medium), so only a
	// word that cannot be a drive is asked for: `device list` once answered with
	// the drive of the current folder.
	if cmdType != CommandDevice || (len(path) > 1 && path[1] != ':' && !strings.HasPrefix(path, `\\`)) {
		_, statErr = os.Stat(path)
	}
	if statErr != nil {
		resourceType := "Path"
		if cmdType == CommandDevice {
			resourceType = "Drive"
		} else if cmdType == CommandFolder {
			resourceType = "Folder"
		} else if cmdType == CommandFile {
			resourceType = "File"
		} else if cmdType == CommandNetwork {
			resourceType = "Network path"
		}
		fmt.Fprintf(os.Stderr, "Error: %s \"%s\" does not exist or is not accessible.\n", resourceType, path)
		// Nothing was measured, so nothing is claimed: an unreachable target
		// is *Not proven* and exit 11, never the zero it used to be.
		missErr := preRunError(fmt.Errorf("%s %q does not exist or is not accessible: %w", strings.ToLower(resourceType), path, statErr))
		historyLogger.SetCommand(operation, path, operation)
		historyLogger.SetError(missErr)
		runFailure(missErr)
		return
	}

	// A word that is no operation is a usage error, the same one an unknown
	// first word gets, and nothing about the target is printed or recorded.
	if cmd.NArg() >= 2 && !isOperationWord(cmd.Arg(1)) {
		err := exitClassf(10, "Unknown command %q", cmd.Arg(1))
		if v := verbOf(cmd.Arg(1)); v != "" {
			err = exitClassf(10, "%s goes before its target: filedo %s %s .. (filedo help %s)", v, v, quoteCommandArg(path), v)
		}
		fmt.Fprintf(os.Stderr, "Error: %s\n", formatCLIError(err))
		runFailure(err)
		return
	}

	restoreModes, rmErr := applyPendingRunModes(operation)
	if rmErr != nil {
		reportOpError(rmErr, path, historyLogger)
		return
	}
	defer restoreModes()

	if operation != "copy" && operation != "check-duplicates" {
		if perr := refusePlanOutUnsupported(operation); perr != nil {
			reportOpError(perr, path, historyLogger)
			return
		}
	} else if operation == "copy" {
		if perr := validatePlanOutForNonCD("copy"); perr != nil {
			reportOpError(perr, path, historyLogger)
			return
		}
	}
	switch operation {
	case "info":
		if aerr := refuseAtomicOnReadOnly("info", "reading file, folder, device or network info is read-only"); aerr != nil {
			reportOpError(aerr, path, historyLogger)
			return
		}
	case "speed":
		if aerr := refuseAtomicOnReadOnly("speed", "benchmarking raw sequential device speed does not use --atomic"); aerr != nil {
			reportOpError(aerr, path, historyLogger)
			return
		}
	case "fill-verify":
		if aerr := refuseAtomicOnReadOnly("fill verify", "verifying existing test files is read-only"); aerr != nil {
			reportOpError(aerr, path, historyLogger)
			return
		}
	case "fill", "clean", "test", "probe", "recover":
		if isAtomicMode() {
			reportOpError(refuseAtomicIrreversible(operation, "this operation cannot be rolled back"), path, historyLogger)
			return
		}
	}

	// The system drive: writes (speed, fill, test) are redirected to the
	// temp folder, and clean looks where they went (effectiveTarget).
	if cmd.NArg() >= 2 {
		var redirectErr error
		path, redirectErr = effectiveTarget(cmd.Arg(1), path)
		if redirectErr != nil {
			fmt.Fprintf(os.Stderr, "Error: %s\n", formatCLIError(redirectErr))
			runFailure(redirectErr)
			return
		}
	}

	handler := getCommandHandler(cmdType)

	historyLogger.SetCommand(operation, path, operation)
	// Defence in depth: the fdsec family never reaches this function, but a
	// parameter dump of raw args is exactly how a credential ends up on disk.
	historyLogger.SetParameter("args", redactCredentialArgs(args))

	// Check if this is a clean command
	if cmd.NArg() >= 2 {
		cleanParam := strings.ToLower(cmd.Arg(1))
		if cleanParam == "cln" || cleanParam == "clean" || cleanParam == "c" {
			historyLogger.SetCommand("clean", path, "clean")
			runStep("clean", path)
			// clean lists what it will remove and asks; --yes skips the
			// question, never the name-and-content check (SP-0026 CAP-14).
			assumeYes := false
			for i := 2; i < cmd.NArg(); i++ {
				switch strings.ToLower(cmd.Arg(i)) {
				case "--yes", "-y", "yes", "y", "--force", "/y":
					assumeYes = true
				default:
					reportOpError(exitClassf(10, "unknown option %q for clean - the only option is --yes", cmd.Arg(i)), path, historyLogger)
					return
				}
			}
			if assumeYes {
				historyLogger.SetParameter("assumeYes", true)
			}
			// Special handling for network clean to pass logger
			var err error
			if cmdTypeName == "network" {
				err = runNetworkFillClean(path, assumeYes, historyLogger)
			} else {
				err = handler.FillClean(path, assumeYes)
			}
			if err != nil {
				reportOpError(err, path, historyLogger)
				return
			}
			historyLogger.SetSuccess()
			return
		}

		// Check if this is a check-duplicates command
		duplicatesParam := strings.ToLower(cmd.Arg(1))
		if duplicatesParam == "check-duplicates" || duplicatesParam == "cd" || duplicatesParam == "duplicate" {
			historyLogger.SetCommand("check-duplicates", path, "check-duplicates")
			runStep("check-duplicates", path)

			// Collect additional arguments if any
			var dupArgs []string
			if cmd.NArg() > 2 {
				dupArgs = cmd.Args()[2:]
			}

			err := handler.CheckDuplicates(path, dupArgs)
			if err != nil {
				reportOpError(err, path, historyLogger)
				return
			}
			historyLogger.SetSuccess()
			return
		}
	}

	// Check if this is a speed test
	if cmd.NArg() >= 2 && strings.ToLower(cmd.Arg(1)) == "speed" {
		if isDryRun() {
			if err := refuseDryRunOnReadOnly("speed", "benchmarking raw sequential device speed cannot be simulated as a dry run"); err != nil {
				reportOpError(err, path, historyLogger)
				return
			}
			historyLogger.SetSuccess()
			return
		}
		historyLogger.SetCommand("speed", path, "speed")
		runStep("speed", path)
		// speed [size|max] [nodel] [short], in any order. A word that is none
		// of these is a usage error, never a silent 1 MB test (SP-0024 CLI-25).
		sizeParam := "100" // Default size
		sizeSet := false
		noDelete := false
		shortFormat := false
		for i := 2; i < cmd.NArg(); i++ {
			arg := strings.ToLower(cmd.Arg(i))
			switch {
			case arg == "no" || arg == "nodel" || arg == "nodelete":
				noDelete = true
				historyLogger.SetParameter("noDelete", true)
			case arg == "short" || arg == "s":
				shortFormat = true
				historyLogger.SetParameter("shortFormat", true)
			case !sizeSet && arg == "max":
				sizeParam, sizeSet = "10240", true // 10GB
				historyLogger.SetParameter("actualSize", "10240MB")
			case !sizeSet && !looksLikeOption(arg):
				sizeParam, sizeSet = cmd.Arg(i), true
			default:
				reportOpError(refusedWord("speed", cmd.Arg(i), "speed [size|max] [nodel] [short]"), path, historyLogger)
				return
			}
		}
		historyLogger.SetParameter("size", sizeParam)
		if _, err := parseSizeMB(sizeParam, 1, 10240); err != nil {
			reportOpError(err, path, historyLogger)
			return
		}

		// Special handling for network speed test to pass logger
		if cmdTypeName == "network" {
			err := runNetworkSpeedTest(path, sizeParam, noDelete, shortFormat, historyLogger)
			if err != nil {
				reportOpError(err, path, historyLogger)
				return
			}
		} else {
			err := handler.SpeedTest(path, sizeParam, noDelete, shortFormat)
			if err != nil {
				reportOpError(err, path, historyLogger)
				return
			}
		}
		historyLogger.SetSuccess()
		return
	}

	// Check if this is a fill verify command: filedo D: fill verify
	if cmd.NArg() >= 3 &&
		(strings.ToLower(cmd.Arg(1)) == "fill" || strings.ToLower(cmd.Arg(1)) == "f") &&
		(strings.ToLower(cmd.Arg(2)) == "verify" || strings.ToLower(cmd.Arg(2)) == "v") {
		if cmd.NArg() > 3 {
			for i := 3; i < cmd.NArg(); i++ {
				arg := strings.ToLower(cmd.Arg(i))
				if arg == "nohist" || arg == "no_history" {
					continue
				}
				reportOpError(refusedWord("fill verify", cmd.Arg(i), "fill verify"), path, historyLogger)
				return
			}
		}
		if isDryRun() {
			if err := refuseDryRunOnReadOnly("fill verify", "verifying existing test files is read-only"); err != nil {
				reportOpError(err, path, historyLogger)
				return
			}
			historyLogger.SetSuccess()
			return
		}
		historyLogger.SetCommand("fill-verify", path, "fill-verify")
		runStep("fill-verify", path)
		if err := handler.FillVerify(path); err != nil {
			reportOpError(err, path, historyLogger)
			return
		}
		historyLogger.SetSuccess()
		return
	}

	// Check if this is a fill command
	if cmd.NArg() >= 2 && (strings.ToLower(cmd.Arg(1)) == "fill" || strings.ToLower(cmd.Arg(1)) == "f") {
		historyLogger.SetCommand("fill", path, "fill")
		runStep("fill", path)

		// fill [size] [del]. An unreadable or out-of-range size is a usage
		// error and writes nothing: `fill clean`, the cleanup hint FileDO
		// itself used to print, filled the whole drive with 100 MB files
		// (SP-0026 CAP-05, SP-0024 CLI-03/CLI-25).
		sizeParam := "100"
		sizeSet := false
		autoDelete := false
		for i := 2; i < cmd.NArg(); i++ {
			arg := strings.ToLower(cmd.Arg(i))
			switch {
			case arg == "del" || arg == "delete" || arg == "d":
				autoDelete = true
			case !sizeSet && !looksLikeOption(arg):
				sizeParam, sizeSet = cmd.Arg(i), true
			default:
				reportOpError(refusedWord("fill", cmd.Arg(i), "fill [size] [del], or fill verify"), path, historyLogger)
				return
			}
		}

		historyLogger.SetParameter("size", sizeParam)
		if autoDelete {
			historyLogger.SetParameter("autoDelete", true)
		}
		if _, err := parseSizeMB(sizeParam, 1, 10240); err != nil {
			if w := strings.ToLower(sizeParam); w == "clean" || w == "cln" || w == "c" {
				err = fmt.Errorf("%w - to remove FileDO's test files, run: %s", err, cleanupHint(path))
			}
			reportOpError(err, path, historyLogger)
			return
		}

		// Special handling for network fill to pass logger
		if cmdTypeName == "network" {
			err := runNetworkFill(path, sizeParam, autoDelete, historyLogger)
			if err != nil {
				reportOpError(err, path, historyLogger)
				return
			}
		} else {
			err := handler.Fill(path, sizeParam, autoDelete)
			if err != nil {
				reportOpError(err, path, historyLogger)
				return
			}
		}
		historyLogger.SetSuccess()
		return
	}

	// Check if this is a test command
	if cmd.NArg() >= 2 && strings.ToLower(cmd.Arg(1)) == "test" {
		historyLogger.SetCommand("test", path, "test")
		runStep("test", path)

		// Parse additional arguments: optional N (number of files) and optional "del"
		// Supported forms: test | test N | test del | test N del
		// A word that is neither a count nor del is a usage error, never
		// silently ignored (SP-0024 CLI-25).
		const defaultMaxFiles = 100
		const maxTestFiles = 1000000
		maxFiles := defaultMaxFiles
		countSet := false
		autoDelete := false
		for i := 2; i < cmd.NArg(); i++ {
			arg := strings.ToLower(strings.TrimSpace(cmd.Arg(i)))
			if arg == "del" || arg == "delete" || arg == "d" {
				autoDelete = true
				continue
			}
			n, err := strconv.Atoi(arg)
			if countSet || err != nil || n < 1 || n > maxTestFiles {
				reportOpError(refusedWord("test", cmd.Arg(i), fmt.Sprintf("test [number of files, 1..%d] [del]", maxTestFiles)), path, historyLogger)
				return
			}
			maxFiles, countSet = n, true
		}
		if autoDelete {
			historyLogger.SetParameter("autoDelete", true)
		}
		if maxFiles != defaultMaxFiles {
			historyLogger.SetParameter("maxFiles", maxFiles)
		}

		if isDryRun() {
			runNumber("plannedFiles", int64(maxFiles))
			runSetData(map[string]interface{}{
				"dryRun":       true,
				"target":       path,
				"autoDelete":   autoDelete,
				"undoFeasible": false,
				"undoStorage":  "none",
			})
			fmt.Printf("Dry run (test): would write and verify up to %d test file(s) at %s; nothing written.\n", maxFiles, path)
			historyLogger.SetSuccess()
			return
		}

		// Special handling for network test to pass logger
		if cmdTypeName == "network" {
			err := runNetworkTest(path, autoDelete, maxFiles, historyLogger)
			if err != nil {
				reportOpError(err, path, historyLogger)
				return
			}
		} else {
			err := handler.Test(path, autoDelete, maxFiles)
			if err != nil {
				reportOpError(err, path, historyLogger)
				return
			}
		}
		historyLogger.SetSuccess()
		return
	}

	// Check if this is a probe command
	if cmd.NArg() >= 2 && strings.ToLower(cmd.Arg(1)) == "probe" {
		historyLogger.SetCommand("probe", path, "probe")
		runStep("probe", path)

		// Optional flags:
		//  yes|y|allright|force -> skip interactive confirmations
		//  fix|repair|format     -> offer/perform quick format if drive becomes unreadable after probe
		assumeYes := false
		autoRepair := false
		for i := 2; i < cmd.NArg(); i++ {
			arg := strings.ToLower(strings.TrimSpace(cmd.Arg(i)))
			switch arg {
			case "yes", "y", "allright", "force":
				assumeYes = true
			case "fix", "repair", "format":
				autoRepair = true
			case "nohist", "no_history":
			default:
				reportOpError(exitClassf(10, "unknown option %q for probe", cmd.Arg(i)), path, historyLogger)
				return
			}
		}
		if assumeYes {
			historyLogger.SetParameter("assumeYes", true)
		}
		if autoRepair {
			historyLogger.SetParameter("autoRepair", true)
		}

		if isDryRun() {
			if !autoRepair {
				if err := refuseDryRunOnReadOnly("probe", "probing a drive without fix/repair is read-only"); err != nil {
					reportOpError(err, path, historyLogger)
					return
				}
				historyLogger.SetSuccess()
				return
			}
			runSetData(map[string]interface{}{
				"dryRun":               true,
				"target":               path,
				"autoRepair":           true,
				"undoFeasible":         false,
				"undoStorage":          "none",
				"requiresConfirmation": !assumeYes,
			})
			fmt.Printf("Dry run (probe fix): would probe and repair %s if needed; nothing modified.\n", path)
			historyLogger.SetSuccess()
			return
		}

		err := handler.Probe(path, assumeYes, autoRepair)
		if err != nil {
			reportOpError(err, path, historyLogger)
			return
		}
		historyLogger.SetSuccess()
		return
	}

	// Check if this is a recover command (device only)
	if cmd.NArg() >= 2 {
		recoverParam := strings.ToLower(cmd.Arg(1))
		if recoverParam == "recover" || recoverParam == "repair" {
			historyLogger.SetCommand("recover", path, "recover")
			runStep("recover", path)

			if cmdTypeName != "device" {
				reportOpError(exitClassf(10, "recover command is only supported for local drive letters (e.g. D:)"), path, historyLogger)
				return
			}

			// Optional flags:
			//  yes|y|allright|force -> skip interactive confirmations
			//  format|fmt|forceformat -> force quick format path
			assumeYes := false
			forceFormat := false
			for i := 2; i < cmd.NArg(); i++ {
				arg := strings.ToLower(strings.TrimSpace(cmd.Arg(i)))
				switch arg {
				case "yes", "y", "allright", "force":
					assumeYes = true
				case "format", "fmt", "forceformat":
					forceFormat = true
				case "nohist", "no_history":
				default:
					reportOpError(exitClassf(10, "unknown option %q for recover", cmd.Arg(i)), path, historyLogger)
					return
				}
			}
			if assumeYes {
				historyLogger.SetParameter("assumeYes", true)
			}
			if forceFormat {
				historyLogger.SetParameter("forceFormat", true)
			}

			if isDryRun() {
				runSetData(map[string]interface{}{
					"dryRun":               true,
					"target":               path,
					"forceFormat":          forceFormat,
					"undoFeasible":         false,
					"undoStorage":          "none",
					"requiresConfirmation": !assumeYes,
				})
				fmt.Printf("Dry run (recover): would inspect and recover %s; nothing modified.\n", path)
				historyLogger.SetSuccess()
				return
			}

			err := runDeviceRecoverCheck(path, assumeYes, forceFormat)
			if err != nil {
				reportOpError(err, path, historyLogger)
				return
			}
			historyLogger.SetSuccess()
			return
		}
	}

	// Check if this is a copy command
	if cmd.NArg() >= 3 {
		copyParam := strings.ToLower(cmd.Arg(1))
		if copyParam == "copy" || copyParam == "cp" || copyParam == "c" {
			historyLogger.SetCommand("copy", path, "copy")
			runStep("copy", path)
			targetPath := cmd.Arg(2)
			historyLogger.SetParameter("targetPath", targetPath)
			if err := parseCopyFlags("copy", cmd.Args()[3:]); err != nil {
				reportOpError(err, path, historyLogger)
				return
			}
			if copyResume {
				historyLogger.SetParameter("resume", true)
			}

			if isDryRun() {
				effectiveSrc := path
				if cmdType == CommandDevice {
					effectiveSrc = deviceRootPath(path)
				}
				if err := runCopyDryRun("copy", effectiveSrc, targetPath, copyConflictPolicy, copyAllowPermanent, activeDryRun().PlanOut); err != nil {
					reportOpError(err, path, historyLogger)
					return
				}
				historyLogger.SetSuccess()
				return
			}

			folderDatesSource := path
			if cmdType == CommandDevice {
				folderDatesSource = deviceRootPath(path)
			}
			err := runKeepingFolderDates(folderDatesSource, targetPath, func() error { return handler.Copy(path, targetPath) })
			if err != nil {
				reportOpError(err, path, historyLogger)
				return
			}
			historyLogger.SetSuccess()
			return
		}
	}

	// Check if this is a wipe command
	if cmd.NArg() >= 2 {
		wipeParam := strings.ToLower(cmd.Arg(1))
		if wipeParam == "wipe" || wipeParam == "w" {
			historyLogger.SetCommand("wipe", path, "wipe")
			runStep("wipe", path)

			// Collect trailing arguments (e.g. --yes / --force) if any
			var wipeArgs []string
			if cmd.NArg() > 2 {
				wipeArgs = cmd.Args()[2:]
			}

			err := handler.Wipe(path, wipeArgs)
			if err != nil {
				reportOpError(err, path, historyLogger)
				return
			}
			historyLogger.SetSuccess()
			return
		}
	}

	// Regular info command
	if isDryRun() {
		if err := refuseDryRunOnReadOnly("info", "reading file, folder, device or network info is read-only"); err != nil {
			reportOpError(err, path, historyLogger)
			return
		}
		historyLogger.SetSuccess()
		return
	}
	historyLogger.SetCommand("info", path, "info")
	runStep("info", path)
	fullScan := cmd.NArg() > 1 && (strings.ToLower(cmd.Arg(1)) == "info" || strings.ToLower(cmd.Arg(1)) == "i")
	shortFormat := cmd.NArg() > 1 && (strings.ToLower(cmd.Arg(1)) == "short" || strings.ToLower(cmd.Arg(1)) == "s")
	// `health` reads the drive health counters only: no walk of the volume.
	healthOnly := cmd.NArg() > 1 && strings.EqualFold(cmd.Arg(1), "health")
	if healthOnly && cmdType != CommandDevice {
		reportOpError(exitClassf(10, "health is only supported for a drive"), path, historyLogger)
		return
	}
	jsonFormat := !jsonOutputMode && cmdType == CommandDevice && (fullScan || healthOnly) && cmd.NArg() >= 3 &&
		strings.EqualFold(cmd.Arg(2), "json")

	optStart := 2
	if cmd.NArg() > 1 && isInfoOptionToken(cmd.Arg(1)) {
		optStart = 1
	}

	hashAlgo := ""
	includeText := false
	wantACL := false
	var alsoPaths []string

	// Reject unknown trailing options instead of silently ignoring them (FILEDO-0297).
	for i := optStart; i < cmd.NArg(); i++ {
		raw := cmd.Arg(i)
		arg := strings.ToLower(raw)
		if arg == "nohist" || arg == "no_history" {
			continue
		}
		if jsonFormat && i == 2 && arg == "json" {
			continue
		}
		if healthOnly {
			reportOpError(exitClassf(10, "unknown option %q for health", raw), path, historyLogger)
			return
		}
		// `info short` is a form in use: the Command page's "short" box appends
		// the word after the operation.
		if arg == "short" || arg == "s" {
			shortFormat = true
			continue
		}
		key, inlineVal, hasEq := splitFlagToken(raw)
		switch key {
		case "--hash", "-hash", "--checksum", "-checksum":
			if hasEq {
				a, aerr := normalizeHashAlgo(inlineVal)
				if aerr != nil {
					reportOpError(aerr, path, historyLogger)
					return
				}
				hashAlgo = a
			} else if i+1 < cmd.NArg() {
				if a, aerr := normalizeHashAlgo(cmd.Arg(i + 1)); aerr == nil {
					hashAlgo = a
					i++
				} else {
					hashAlgo = "sha256"
				}
			} else {
				hashAlgo = "sha256"
			}
			continue
		case "--text", "-text", "--text-info", "-text-info":
			if hasEq {
				reportOpError(exitClassf(10, "%s does not take a value", key), path, historyLogger)
				return
			}
			includeText = true
			continue
		case "--acl", "-acl":
			if hasEq {
				reportOpError(exitClassf(10, "%s does not take a value", key), path, historyLogger)
				return
			}
			wantACL = true
			continue
		case "--also", "-also":
			if !hasEq && i+1 < cmd.NArg() {
				i++
				inlineVal = cmd.Arg(i)
			}
			if inlineVal == "" {
				reportOpError(exitClassf(10, "%s needs a path", key), path, historyLogger)
				return
			}
			alsoPaths = append(alsoPaths, inlineVal)
			continue
		}
		reportOpError(exitClassf(10, "unknown option %q for info", raw), path, historyLogger)
		return
	}

	if (hashAlgo != "" || includeText) && cmdType != CommandFile {
		reportOpError(exitClassf(10, "--hash and --text are only supported for file info"), path, historyLogger)
		return
	}

	if len(alsoPaths) > 0 && !wantACL {
		reportOpError(exitClassf(10, "--also is only used with --acl"), path, historyLogger)
		return
	}
	if wantACL && cmdType == CommandDevice {
		reportOpError(exitClassf(10, "--acl is only supported for a file or folder"), path, historyLogger)
		return
	}
	if wantACL {
		historyLogger.SetParameter("acl", true)
	}

	if fullScan && !jsonFormat {
		historyLogger.SetParameter("fullScan", true)
	}
	if shortFormat {
		historyLogger.SetParameter("shortFormat", true)
	}
	if jsonFormat || jsonOutputMode {
		historyLogger.SetParameter("jsonFormat", true)
	}
	if hashAlgo != "" {
		historyLogger.SetParameter("hash", hashAlgo)
	}
	if includeText {
		historyLogger.SetParameter("text", true)
	}

	// Special handling for folder short format
	if cmdType == CommandFolder && shortFormat {
		fullScan = true
	}

	// Folder and device short format print the short form of the one scan;
	// it used to scan a second time after handler.Info (AUD-10-F1).
	var result string
	var err error
	switch {
	case healthOnly:
		var doc DriveHealthJSON
		if doc, err = getDriveHealthOnly(path); err == nil {
			switch {
			case jsonOutputMode:
				recordDriveHealthOutcome(doc)
			case jsonFormat:
				result, err = doc.MarshalJSONLine()
			default:
				result = doc.Health.FormatHealthBlock()
			}
		}
	case jsonFormat:
		var info DeviceInfo
		if info, err = getDeviceInfoReadOnly(path); err == nil {
			recordDeviceInfoOutcome(info)
			result, err = info.MarshalJSONLine()
		}
	case jsonOutputMode && cmdType == CommandDevice:
		var info DeviceInfo
		if info, err = getDeviceInfoReadOnly(path); err == nil {
			recordDeviceInfoOutcome(info)
		}
	case jsonOutputMode && cmdType == CommandFolder:
		var info FolderInfo
		if info, err = getFolderInfo(path, fullScan); err == nil {
			recordFolderInfoOutcome(info)
		}
	case cmdType == CommandFile && (jsonOutputMode || hashAlgo != "" || includeText):
		var info FileInfo
		if info, err = getFileInfo(path, fullScan); err == nil {
			if hashAlgo != "" || includeText {
				err = enrichFileInfo(&info, hashAlgo, includeText)
			}
			if err == nil {
				recordFileInfoOutcome(info)
				if !jsonOutputMode {
					if shortFormat {
						result = info.StringShort()
					} else {
						result = info.String()
					}
				}
			}
		}
	case jsonOutputMode && cmdType == CommandNetwork:
		var info NetworkInfo
		if info, err = getNetworkInfo(path, fullScan); err == nil {
			recordNetworkInfoOutcome(info)
		}
	case shortFormat && cmdType == CommandFolder:
		var info FolderInfo
		if info, err = getFolderInfo(path, fullScan); err == nil {
			recordFolderInfoOutcome(info)
			result = info.StringShort()
		}
	case shortFormat && cmdType == CommandDevice:
		var info DeviceInfo
		if info, err = getDeviceInfoShort(path); err == nil {
			recordDeviceInfoOutcome(info)
			result = info.StringShort()
		}
	case cmdType == CommandDevice:
		var info DeviceInfo
		if info, err = getDeviceInfo(path, fullScan); err == nil {
			recordDeviceInfoOutcome(info)
			if !fullScan {
				result = info.String()
			}
		}
	case cmdType == CommandFolder:
		var info FolderInfo
		if info, err = getFolderInfo(path, fullScan); err == nil {
			recordFolderInfoOutcome(info)
			result = info.String()
		}
	case cmdType == CommandFile:
		var info FileInfo
		if info, err = getFileInfo(path, fullScan); err == nil {
			recordFileInfoOutcome(info)
			result = info.String()
		}
	case cmdType == CommandNetwork:
		var info NetworkInfo
		if info, err = getNetworkInfo(path, fullScan); err == nil {
			recordNetworkInfoOutcome(info)
			result = info.String()
		}
	default:
		result, err = handler.Info(path, fullScan)
	}
	if err != nil {
		reportOpError(err, path, historyLogger)
		return
	}
	if result != "" {
		fmt.Println(strings.TrimRight(result, "\n")) // the result line starts a line of its own
	}
	if wantACL {
		if err := recordPermissions(append([]string{path}, alsoPaths...)); err != nil {
			reportOpError(err, path, historyLogger)
			return
		}
	}

	historyLogger.SetSuccess()
}
