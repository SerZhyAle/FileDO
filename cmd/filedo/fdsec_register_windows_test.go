//go:build windows

package main

// Black-box tests for `fdsec register` / `fdsec unregister`.
//
// They drive the real command and read the real registry, but never the
// user's own shell: FILEDO_FDSEC_REG_ROOT points the whole registration at a
// scratch key under HKCU, the way FILEDO_FDSEC_REVEAL_ROOT moves the reveal
// sandbox. What is exercised is therefore the shipped code path, with only
// the location changed - the key names, the command lines, the ownership
// checks and the stand-down rule are the ones a real registration uses.

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"filedo/statedir"

	"golang.org/x/sys/windows/registry"
)

// regSeam creates a scratch registry root for one test and removes it
// afterwards, returning the root path and the two scope prefixes under it.
func regSeam(t *testing.T) (root, userClasses, machineClasses string) {
	t.Helper()
	root = fmt.Sprintf(`Software\FileDO\test-shell\%d-%d`, os.Getpid(), time.Now().UnixNano())
	t.Cleanup(func() { deleteSeamTree(root) })
	return root, root + `\user\Classes`, root + `\machine\Classes`
}

func deleteSeamTree(path string) {
	k, err := registry.OpenKey(registry.CURRENT_USER, path, registry.ENUMERATE_SUB_KEYS)
	if err != nil {
		return
	}
	children, _ := k.ReadSubKeyNames(-1)
	k.Close()
	for _, c := range children {
		deleteSeamTree(path + `\` + c)
	}
	_ = registry.DeleteKey(registry.CURRENT_USER, path)
}

// runReg runs filedo with the registry seam set. It is `run` with one more
// environment entry; keeping it separate leaves the shared helper untouched
// for the suite that must NOT be able to write to the registry at all.
func runReg(t *testing.T, wd, seam string, args ...string) (string, int) {
	t.Helper()
	cmd := exec.Command(filedoExe, args...)
	cmd.Dir = wd
	cmd.Env = append(os.Environ(),
		"FILEDO_FDSEC_NO_LAUNCH=1",
		"FILEDO_FDSEC_REVEAL_ROOT="+revealRoot(wd),
		statedir.EnvOverride+"="+wd,
		"FILEDO_FDSEC_REG_ROOT="+seam,
	)
	// Whether the FileDO package is installed is a fact about the developer's
	// machine, not about the code under test. A test that is about the package
	// sets the seam itself; every other one runs as if there were none.
	if os.Getenv(fdsecPackagedMenuEnv) == "" {
		cmd.Env = append(cmd.Env, fdsecPackagedMenuEnv+"=0")
	}
	if os.Getenv(shellSettingsKeyEnv) == "" {
		cmd.Env = append(cmd.Env, shellSettingsKeyEnv+"="+seam+`\settings`)
	}
	if os.Getenv(shellUILangEnv) == "" {
		cmd.Env = append(cmd.Env, shellUILangEnv+"=en")
	}
	cmd.Stdin = strings.NewReader("")
	out, err := cmd.CombinedOutput()
	code := 0
	if err != nil {
		ee, ok := err.(*exec.ExitError)
		if !ok {
			t.Fatalf("running filedo %v: %v", args, err)
		}
		code = ee.ExitCode()
	}
	return string(out), code
}

func regString(t *testing.T, key, name string) (string, bool) {
	t.Helper()
	k, err := registry.OpenKey(registry.CURRENT_USER, key, registry.QUERY_VALUE)
	if err != nil {
		return "", false
	}
	defer k.Close()
	v, _, err := k.GetStringValue(name)
	if err != nil {
		return "", false
	}
	return v, true
}

func mustRegString(t *testing.T, key, name string) string {
	t.Helper()
	v, ok := regString(t, key, name)
	if !ok {
		t.Fatalf("%s\\%s (value %q) is missing", "HKCU", key, name)
	}
	return v
}

// The two things SP-0005 9.1 registers, and nothing else: the cascading
// "File DO.." group on all files, and the .fd-sec document type.
func TestFdsecRegisterWritesTheGroupAndTheDocumentType(t *testing.T) {
	dir := t.TempDir()
	seam, userClasses, _ := regSeam(t)

	out, code := runReg(t, dir, seam, "fdsec", "register")
	if code != 0 {
		t.Fatalf("exit %d, want 0\n%s", code, out)
	}

	if got := mustRegString(t, userClasses+`\.fd-sec`, ""); got != "FileDO.SecureContainer" {
		t.Errorf(".fd-sec points at %q, want the FileDO document type", got)
	}
	// The open command, asserted byte-for-byte against fdsecOpenCommand in
	// fdsec_register_open_test.go; here it is enough to see it land in the
	// registry unchanged.
	open := mustRegString(t, userClasses+`\FileDO.SecureContainer\shell\open\command`, "")
	if !strings.Contains(strings.ToLower(open), `"%1" unsecure start`) {
		t.Errorf("the open command does not unsecure and start the clicked container: %q", open)
	}
	if !strings.Contains(strings.ToLower(open), ".exe") {
		t.Errorf("the open command does not name an executable: %q", open)
	}
	if strings.Contains(strings.ToLower(open), "filedo_win.exe") {
		t.Errorf("the open command still names the GUI: %q", open)
	}
	// The document type carries no verb of its own any more: everything a
	// container needs is in the group, which is on every file.
	if _, ok := regString(t, userClasses+`\FileDO.SecureContainer\shell\unsecure`, ""); ok {
		t.Error("the retired \"Unsecure here\" verb was written again")
	}
	if _, ok := regString(t, userClasses+`\*\shell\FileDO.Secure`, ""); ok {
		t.Error("the retired single all-files verb was written again")
	}
	// An icon, or the document type shows the generic unknown-file page.
	if _, ok := regString(t, userClasses+`\FileDO.SecureContainer\DefaultIcon`, ""); !ok {
		t.Error("the document type has no icon")
	}

	// The group. An EMPTY SubCommands value is what makes the shell read the
	// `shell` subkey below as a cascade; a missing one makes the key an
	// ordinary verb with no command, which draws a dead entry.
	group := userClasses + `\*\shell\FileDO`
	if label := mustRegString(t, group, "MUIVerb"); label != "File DO.." {
		t.Errorf("the group is labelled %q", label)
	}
	if v, ok := regString(t, group, "SubCommands"); !ok || v != "" {
		t.Errorf("SubCommands is %q (present=%v), want an empty string", v, ok)
	}
	// A (Default) value on the group makes the shell build the sub-menu empty:
	// the arrow is drawn and nothing opens. Found on a real Windows 11 machine
	// by asking the shell for the menu; the label lives in MUIVerb alone.
	if v, ok := regString(t, group, ""); ok {
		t.Errorf("the group has a (Default) value %q - the sub-menu would open empty", v)
	}

	// Every entry the owner asked for, each one running the verb it says.
	for _, want := range []struct{ key, label, cmd, appliesTo string }{
		{"10Secure", "Secure", `"%1" secure`, ""},
		{"20SecureDel", "Secure and delete original", `"%1" secure del -y`, ""},
		{"30SecureWipe", "Secure and wipe original", `"%1" secure wipe`, ""},
		{"40SecureRename", "Secure with a random name", `"%1" secure rename`, ""},
		{"50Unsecure", "Unsecure", `"%1" unsecure`, fdsecContainerAppliesTo},
		{"60UnsecureDel", "Unsecure and delete container", `"%1" unsecure del -y`, fdsecContainerAppliesTo},
		{"65UnsecureStart", "Unsecure and start", `"%1" unsecure start`, fdsecContainerAppliesTo},
		{"70Wipe", "Wipe this file", `file "%1" wipe`, ""},
		{"80Check", "Check this file", `check "%1"`, ""},
		{"90Info", "Info", `file "%1" info`, ""},
	} {
		item := group + `\shell\` + want.key
		if label := mustRegString(t, item, "MUIVerb"); label != want.label {
			t.Errorf("%s is labelled %q, want %q", want.key, label, want.label)
		}
		if applies, hasApplies := regString(t, item, "AppliesTo"); want.appliesTo == "" {
			if hasApplies {
				t.Errorf("%s unexpectedly sets AppliesTo=%q", want.key, applies)
			}
		} else if !hasApplies || applies != want.appliesTo {
			t.Errorf("%s AppliesTo = %q (present=%v), want %q", want.key, applies, hasApplies, want.appliesTo)
		}
		cmd := mustRegString(t, item+`\command`, "")
		if !strings.Contains(cmd, want.cmd) {
			t.Errorf("%s runs %q, want it to contain %q", want.key, cmd, want.cmd)
		}
		// Explorer closes the window when the process ends, so every entry
		// has to hold it open or its output is unreadable.
		if !strings.Contains(cmd, "--pause") {
			t.Errorf("%s does not hold the console open: %q", want.key, cmd)
		}
	}

	// The folder-only "File DO.." group (FILEDO-0756).
	folderGroup := userClasses + `\Directory\shell\FileDO`
	if label := mustRegString(t, folderGroup, "MUIVerb"); label != "File DO.." {
		t.Errorf("the folder group is labelled %q", label)
	}
	if v, ok := regString(t, folderGroup, "SubCommands"); !ok || v != "" {
		t.Errorf("folder SubCommands is %q (present=%v), want an empty string", v, ok)
	}
	if v, ok := regString(t, folderGroup, ""); ok {
		t.Errorf("the folder group has a (Default) value %q - the sub-menu would open empty", v)
	}
	if _, ok := regString(t, folderGroup, fdsecOwnerValue); !ok {
		t.Errorf("the folder group is missing %s", fdsecOwnerValue)
	}
	for _, want := range fdsecFolderMenuItems {
		item := folderGroup + `\shell\` + want.key
		if label := mustRegString(t, item, "MUIVerb"); label != want.label {
			t.Errorf("folder %s is labelled %q, want %q", want.key, label, want.label)
		}
		if model := mustRegString(t, item, "MultiSelectModel"); model != "Player" {
			t.Errorf("folder %s MultiSelectModel = %q, want Player", want.key, model)
		}
		cmd := mustRegString(t, item+`\command`, "")
		if !strings.Contains(cmd, want.args) || !strings.Contains(cmd, "--pause") || !strings.Contains(cmd, "--no-history") {
			t.Errorf("folder %s runs %q, want %q with --pause --no-history", want.key, cmd, want.args)
		}
	}

	// The report has to name what it wrote: a registration nobody can read
	// back is one nobody can undo by hand.
	for _, want := range []string{".fd-sec", "FileDO.SecureContainer", "File DO..", `Directory\shell\FileDO`, "Open in AI assistant", "unregister"} {
		if !strings.Contains(out, want) {
			t.Errorf("the report never mentions %q\n%s", want, out)
		}
	}
}

// An upgrade takes the first shape's entries away rather than leaving them
// beside the group, where they would say the same thing twice.
func TestFdsecRegisterRemovesTheRetiredEntries(t *testing.T) {
	dir := t.TempDir()
	seam, userClasses, _ := regSeam(t)

	// The old shape, written by hand with FileDO's own mark on it - which is
	// what an earlier version left behind.
	for _, v := range []struct{ key, name, value string }{
		{userClasses + `\*\shell\FileDO.Secure`, "", "Secure with FileDO"},
		{userClasses + `\*\shell\FileDO.Secure`, "FileDO.RegisteredBy", `C:\Program Files\FileDO\filedo.exe`},
		{userClasses + `\*\shell\FileDO.Secure\command`, "", `"C:\Program Files\FileDO\filedo.exe" "%1" secure`},
		{userClasses + `\FileDO.SecureContainer\shell\unsecure`, "", "Unsecure here"},
		{userClasses + `\FileDO.SecureContainer\shell\unsecure\command`, "", `"C:\Program Files\FileDO\filedo.exe" "%1" unsecure here`},
	} {
		k, _, err := registry.CreateKey(registry.CURRENT_USER, v.key, registry.SET_VALUE)
		if err != nil {
			t.Fatal(err)
		}
		if err := k.SetStringValue(v.name, v.value); err != nil {
			t.Fatal(err)
		}
		k.Close()
	}

	out, code := runReg(t, dir, seam, "fdsec", "register")
	if code != 0 {
		t.Fatalf("exit %d, want 0\n%s", code, out)
	}
	if _, ok := regString(t, userClasses+`\*\shell\FileDO.Secure\command`, ""); ok {
		t.Error("the retired single verb survived a re-register")
	}
	if _, ok := regString(t, userClasses+`\FileDO.SecureContainer\shell\unsecure\command`, ""); ok {
		t.Error("the retired \"Unsecure here\" verb survived a re-register")
	}
	if !strings.Contains(out, "retired") {
		t.Errorf("the report does not say what it took away\n%s", out)
	}
}

// An earlier build wrote a (Default) on the group, and that value is what made
// the sub-menu open empty. Writing the right shape over it does not remove it,
// so a re-register has to.
func TestFdsecRegisterHealsAGroupDefaultValue(t *testing.T) {
	dir := t.TempDir()
	seam, userClasses, _ := regSeam(t)

	group := userClasses + `\*\shell\FileDO`
	folderGroup := userClasses + `\Directory\shell\FileDO`
	for _, g := range []string{group, folderGroup} {
		k, _, err := registry.CreateKey(registry.CURRENT_USER, g, registry.SET_VALUE)
		if err != nil {
			t.Fatal(err)
		}
		if err := k.SetStringValue("", "File DO.."); err != nil {
			t.Fatal(err)
		}
		k.Close()
	}

	if out, code := runReg(t, dir, seam, "fdsec", "register"); code != 0 {
		t.Fatalf("exit %d, want 0\n%s", code, out)
	}
	for _, g := range []string{group, folderGroup} {
		if v, ok := regString(t, g, ""); ok {
			t.Errorf("%s still has a (Default) value %q after a re-register", g, v)
		}
		if label := mustRegString(t, g, "MUIVerb"); label != "File DO.." {
			t.Errorf("%s lost its label: %q", g, label)
		}
	}
}

// A foreign all-files verb that merely happens to use the old key name is
// somebody else's, and a re-register leaves it where it is.
func TestFdsecRegisterLeavesAnUnmarkedLegacyKeyAlone(t *testing.T) {
	dir := t.TempDir()
	seam, userClasses, _ := regSeam(t)

	k, _, err := registry.CreateKey(registry.CURRENT_USER,
		userClasses+`\*\shell\FileDO.Secure\command`, registry.SET_VALUE)
	if err != nil {
		t.Fatal(err)
	}
	if err := k.SetStringValue("", `"C:\Windows\notepad.exe" "%1"`); err != nil {
		t.Fatal(err)
	}
	k.Close()

	if out, code := runReg(t, dir, seam, "fdsec", "register"); code != 0 {
		t.Fatalf("exit %d, want 0\n%s", code, out)
	}
	got := mustRegString(t, userClasses+`\*\shell\FileDO.Secure\command`, "")
	if !strings.Contains(strings.ToLower(got), "notepad") {
		t.Errorf("an unmarked key was taken away: %q", got)
	}
}

// Unregister removes exactly what register wrote, and is safe to run twice.
func TestFdsecUnregisterRemovesWhatItWrote(t *testing.T) {
	dir := t.TempDir()
	seam, userClasses, _ := regSeam(t)

	if out, code := runReg(t, dir, seam, "fdsec", "register"); code != 0 {
		t.Fatalf("register exit %d\n%s", code, out)
	}
	out, code := runReg(t, dir, seam, "fdsec", "unregister")
	if code != 0 {
		t.Fatalf("unregister exit %d, want 0\n%s", code, out)
	}
	for _, key := range []string{
		userClasses + `\.fd-sec`,
		userClasses + `\FileDO.SecureContainer`,
		userClasses + `\FileDO.SecureContainer\shell\open\command`,
		userClasses + `\*\shell\FileDO`,
		userClasses + `\*\shell\FileDO\shell\10Secure\command`,
		userClasses + `\Directory\shell\FileDO`,
		userClasses + `\Directory\shell\FileDO\shell\10OpenAssistant\command`,
	} {
		if _, ok := regString(t, key, ""); ok {
			t.Errorf("%s survived the unregister", key)
		}
	}

	out, code = runReg(t, dir, seam, "fdsec", "unregister")
	if code != 0 {
		t.Fatalf("a second unregister exit %d, want 0\n%s", code, out)
	}
	if !strings.Contains(out, "Nothing to remove") {
		t.Errorf("a second unregister does not say there was nothing left\n%s", out)
	}
}

// The Store build cannot register: Windows keeps a packaged app's writes under
// Software\Classes to the app, so a register there would report success and
// change nothing Explorer reads. It refuses as a usage error, says where the
// menu comes from, and writes nothing - for register and unregister alike.
func TestFdsecRegisterRefusesInThePackagedBuild(t *testing.T) {
	dir := t.TempDir()
	seam, userClasses, _ := regSeam(t)
	t.Setenv(fdsecAsPackagedEnv, "1")

	for _, sub := range []string{"register", "unregister"} {
		out, code := runReg(t, dir, seam, "fdsec", sub)
		if code != 10 {
			t.Errorf("packaged %s exit %d, want 10 (usage)\n%s", sub, code, out)
		}
		if !strings.Contains(out, "Microsoft Store build") || !strings.Contains(out, "MSI installer") {
			t.Errorf("packaged %s does not say why, or where the menu comes from\n%s", sub, out)
		}
	}
	if _, ok := regString(t, userClasses+`\FileDO.SecureContainer\shell\open\command`, ""); ok {
		t.Error("the packaged build wrote a registration")
	}
}

// The machine-wide registration wins. A per-user copy on top of it would put
// every entry in the menu twice, with no way to tell which one an uninstall
// takes away - so the per-user register stands down and says so.
func TestFdsecPerUserRegisterStandsDownForTheMachineCopy(t *testing.T) {
	dir := t.TempDir()
	seam, userClasses, machineClasses := regSeam(t)

	if out, code := runReg(t, dir, seam, "fdsec", "register", "-all-users"); code != 0 {
		t.Fatalf("machine register exit %d\n%s", code, out)
	}
	if _, ok := regString(t, machineClasses+`\FileDO.SecureContainer\shell\open\command`, ""); !ok {
		t.Fatal("the machine-wide registration was not written")
	}

	out, code := runReg(t, dir, seam, "fdsec", "register")
	if code != 0 {
		t.Fatalf("exit %d, want 0 (standing down is not a failure)\n%s", code, out)
	}
	if !strings.Contains(out, "Already registered for all users") {
		t.Errorf("the stand-down does not say why nothing was written\n%s", out)
	}
	if _, ok := regString(t, userClasses+`\FileDO.SecureContainer\shell\open\command`, ""); ok {
		t.Error("a per-user copy was written on top of the machine-wide one")
	}
	if _, ok := regString(t, userClasses+`\Directory\shell\FileDO`, "MUIVerb"); ok {
		t.Error("a per-user folder group was written on top of the machine-wide one")
	}
}

// FDSEC-17: a per-user copy left by an earlier portable register silently
// wins over a later machine-wide one. register -all-users and unregister
// -all-users both say so, and neither removes it on another account's behalf.
func TestFdsecMachineRegisterReportsAPerUserCopy(t *testing.T) {
	dir := t.TempDir()
	seam, userClasses, _ := regSeam(t)

	if out, code := runReg(t, dir, seam, "fdsec", "register"); code != 0 {
		t.Fatalf("per-user register exit %d\n%s", code, out)
	}
	out, code := runReg(t, dir, seam, "fdsec", "register", "-all-users")
	if code != 0 {
		t.Fatalf("machine register exit %d\n%s", code, out)
	}
	if !strings.Contains(out, "per-user FileDO registration") {
		t.Errorf("register -all-users does not report the per-user copy that wins\n%s", out)
	}
	if _, ok := regString(t, userClasses+`\FileDO.SecureContainer\shell\open\command`, ""); !ok {
		t.Error("the per-user copy must be reported, not removed")
	}
	out, code = runReg(t, dir, seam, "fdsec", "unregister", "-all-users")
	if code != 0 {
		t.Fatalf("machine unregister exit %d\n%s", code, out)
	}
	if !strings.Contains(out, "per-user FileDO registration") {
		t.Errorf("unregister -all-users does not report the per-user copy left behind\n%s", out)
	}
}

// SP-0020 D3: with the FileDO package installed its first-level group is
// already in the menu, so the per-user classic copy is the one that yields -
// and says so. A machine-wide copy is still written, because it serves the
// accounts the per-user package does not, and it says what this account sees.
func TestFdsecRegisterStandsDownForThePackagedMenu(t *testing.T) {
	dir := t.TempDir()
	seam, userClasses, machineClasses := regSeam(t)
	t.Setenv(fdsecPackagedMenuEnv, "1")

	out, code := runReg(t, dir, seam, "fdsec", "register")
	if code != 0 {
		t.Fatalf("exit %d, want 0 (standing down is not a failure)\n%s", code, out)
	}
	if !strings.Contains(out, "FileDO package is installed") || !strings.Contains(out, "nothing written") {
		t.Errorf("the stand-down does not say why nothing was written\n%s", out)
	}
	if _, ok := regString(t, userClasses+`\*\shell\FileDO`, "MUIVerb"); ok {
		t.Error("a per-user classic group was written beside the packaged one")
	}
	if _, ok := regString(t, userClasses+`\Directory\shell\FileDO`, "MUIVerb"); ok {
		t.Error("a per-user classic folder group was written beside the packaged one")
	}

	out, code = runReg(t, dir, seam, "fdsec", "register", "-all-users")
	if code != 0 {
		t.Fatalf("machine register exit %d\n%s", code, out)
	}
	if !strings.Contains(out, "from both") {
		t.Errorf("the machine-wide register does not say this account sees both\n%s", out)
	}
	if _, ok := regString(t, machineClasses+`\*\shell\FileDO`, "MUIVerb"); !ok {
		t.Error("the machine-wide registration was not written")
	}
	if _, ok := regString(t, machineClasses+`\Directory\shell\FileDO`, "MUIVerb"); !ok {
		t.Error("the machine-wide folder group was not written")
	}
}

// The package check itself, against the real API: a family that cannot exist
// is not installed, and the Settings app - registered for every user of a
// desktop Windows - is.
func TestFdsecPackageFamilyInstalled(t *testing.T) {
	if fdsecPackageFamilyInstalled("SZA.FileDO.NoSuchPackage_0000000000000") {
		t.Error("a family nobody could have installed reports as installed")
	}
	const settings = "windows.immersivecontrolpanel_cw5n1h2txyewy"
	if !fdsecPackageFamilyInstalled(settings) {
		t.Skipf("%s is not installed here (a server or a stripped image); the positive answer is unproven on this machine", settings)
	}
}

// A document type that now belongs to another program is that program's.
// Removing it would break an association this command never made.
func TestFdsecUnregisterRefusesAForeignOwner(t *testing.T) {
	dir := t.TempDir()
	seam, userClasses, _ := regSeam(t)

	k, _, err := registry.CreateKey(registry.CURRENT_USER,
		userClasses+`\FileDO.SecureContainer\shell\open\command`, registry.SET_VALUE)
	if err != nil {
		t.Fatal(err)
	}
	if err := k.SetStringValue("", `"C:\Windows\notepad.exe" "%1"`); err != nil {
		t.Fatal(err)
	}
	k.Close()

	out, code := runReg(t, dir, seam, "fdsec", "unregister")
	if code == 0 {
		t.Fatalf("exit 0: a foreign registration was removed\n%s", out)
	}
	if !strings.Contains(strings.ToLower(out), "notepad") {
		t.Errorf("the refusal does not name what it found\n%s", out)
	}
	if _, ok := regString(t, userClasses+`\FileDO.SecureContainer\shell\open\command`, ""); !ok {
		t.Error("the foreign command was removed anyway")
	}
}

// An unmarked Directory\shell\FileDO belongs to whoever wrote it: unregister
// refuses without deleting earlier keys, and cleaning up a marked folder group
// never touches FileDO Commander's separate Directory\shell\FileDOCommander key.
func TestFdsecUnregisterRefusesAForeignFolderGroupAndKeepsCommander(t *testing.T) {
	dir := t.TempDir()
	seam, userClasses, _ := regSeam(t)

	folderGroup := userClasses + `\Directory\shell\FileDO`
	folderCmd := folderGroup + `\shell\10OpenAssistant\command`
	k, _, err := registry.CreateKey(registry.CURRENT_USER, folderCmd, registry.SET_VALUE)
	if err != nil {
		t.Fatal(err)
	}
	if err := k.SetStringValue("", `"C:\Windows\notepad.exe" "%1"`); err != nil {
		t.Fatal(err)
	}
	k.Close()

	out, code := runReg(t, dir, seam, "fdsec", "unregister")
	if code == 0 {
		t.Fatalf("exit 0: a foreign folder group was removed\n%s", out)
	}
	if !strings.Contains(strings.ToLower(out), "notepad") {
		t.Errorf("the refusal does not name what it found\n%s", out)
	}
	if _, ok := regString(t, folderCmd, ""); !ok {
		t.Error("the foreign folder command was removed anyway")
	}

	// Register a marked set, strip only the folder group's mark, and confirm
	// unregister refuses without partially deleting .fd-sec or *\shell\FileDO.
	seam2, userClasses2, _ := regSeam(t)
	if out, code := runReg(t, dir, seam2, "fdsec", "register"); code != 0 {
		t.Fatalf("register exit %d\n%s", code, out)
	}
	fg2 := userClasses2 + `\Directory\shell\FileDO`
	fk, err := registry.OpenKey(registry.CURRENT_USER, fg2, registry.SET_VALUE)
	if err != nil {
		t.Fatal(err)
	}
	if err := fk.DeleteValue(fdsecOwnerValue); err != nil {
		fk.Close()
		t.Fatal(err)
	}
	fk.Close()
	if out, code := runReg(t, dir, seam2, "fdsec", "unregister"); code == 0 {
		t.Fatalf("exit 0: an unmarked folder group was removed\n%s", out)
	}
	for _, kept := range []string{
		userClasses2 + `\FileDO.SecureContainer\shell\open\command`,
		userClasses2 + `\*\shell\FileDO\shell\10Secure\command`,
		fg2 + `\shell\10OpenAssistant\command`,
	} {
		if _, ok := regString(t, kept, ""); !ok {
			t.Errorf("%s was removed despite refusing the unmarked folder group", kept)
		}
	}

	// With the mark intact, unregister removes Directory\shell\FileDO and
	// leaves Directory\shell\FileDOCommander untouched.
	seam3, userClasses3, _ := regSeam(t)
	if out, code := runReg(t, dir, seam3, "fdsec", "register"); code != 0 {
		t.Fatalf("register exit %d\n%s", code, out)
	}
	cmdKey := userClasses3 + `\Directory\shell\FileDOCommander\command`
	ck, _, err := registry.CreateKey(registry.CURRENT_USER, cmdKey, registry.SET_VALUE)
	if err != nil {
		t.Fatal(err)
	}
	if err := ck.SetStringValue("", `"C:\Program Files\FileDO Commander\filedo_commander.exe" "%V"`); err != nil {
		t.Fatal(err)
	}
	ck.Close()
	if out, code := runReg(t, dir, seam3, "fdsec", "unregister"); code != 0 {
		t.Fatalf("unregister exit %d\n%s", code, out)
	}
	if _, ok := regString(t, userClasses3+`\Directory\shell\FileDO\shell\10OpenAssistant\command`, ""); ok {
		t.Error("marked Directory\\shell\\FileDO survived unregister")
	}
	if got := mustRegString(t, cmdKey, ""); !strings.Contains(strings.ToLower(got), "filedo_commander.exe") {
		t.Errorf("Commander folder verb was altered: %q", got)
	}
}

// Whoever owned .fd-sec before FileDO did gets it back.
func TestFdsecUnregisterHandsTheExtensionBack(t *testing.T) {
	dir := t.TempDir()
	seam, userClasses, _ := regSeam(t)

	k, _, err := registry.CreateKey(registry.CURRENT_USER, userClasses+`\.fd-sec`, registry.SET_VALUE)
	if err != nil {
		t.Fatal(err)
	}
	if err := k.SetStringValue("", "Some.Other.Type"); err != nil {
		t.Fatal(err)
	}
	k.Close()

	if out, code := runReg(t, dir, seam, "fdsec", "register"); code != 0 {
		t.Fatalf("register exit %d\n%s", code, out)
	}
	if out, code := runReg(t, dir, seam, "fdsec", "unregister"); code != 0 {
		t.Fatalf("unregister exit %d\n%s", code, out)
	}
	if got := mustRegString(t, userClasses+`\.fd-sec`, ""); got != "Some.Other.Type" {
		t.Errorf(".fd-sec came back as %q, want the previous owner", got)
	}
}

// When FileDOShell.dll sits beside filedo.exe, fdsec register writes unquoted
// MUI indirect strings regardless of UI language and keeps plain English
// fallback (Default) values and the untranslated "File DO.." group label.
func TestFdsecRegister_UsesMuiIndirectStringsWhenDllPresent(t *testing.T) {
	installDir := filepath.Join(t.TempDir(), "FileDO With Spaces")
	if err := os.MkdirAll(installDir, 0o755); err != nil {
		t.Fatal(err)
	}
	body, err := os.ReadFile(filedoExe)
	if err != nil {
		t.Fatal(err)
	}
	exe := filepath.Join(installDir, "filedo.exe")
	if err := os.WriteFile(exe, body, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(installDir, shellMuiDLLName), []byte("dll"), 0o644); err != nil {
		t.Fatal(err)
	}
	seam, userClasses, _ := regSeam(t)
	t.Setenv(shellUILangEnv, "ru")

	if out, code := runRegExe(t, exe, t.TempDir(), seam, "fdsec", "register"); code != 0 {
		t.Fatalf("fdsec register exit %d\n%s", code, out)
	}
	dir := filepath.Dir(mustRegString(t, userClasses+`\`+fdsecProgID, fdsecOwnerValue))
	dll := filepath.Join(dir, shellMuiDLLName)

	if got := mustRegString(t, userClasses+`\`+fdsecProgID, "FriendlyTypeName"); got != shellMuiRef(dll, idsFdsecType) {
		t.Errorf("FriendlyTypeName = %q, want %q", got, shellMuiRef(dll, idsFdsecType))
	}
	if got := mustRegString(t, userClasses+`\`+fdsecProgID, ""); got != fdsecTypeLabel {
		t.Errorf("ProgID (Default) = %q, want English fallback %q", got, fdsecTypeLabel)
	}
	if got := mustRegString(t, userClasses+`\`+fdsecProgID+`\shell\open`, "MUIVerb"); got != shellMuiRef(dll, idsFdsecOpenVerb) {
		t.Errorf("open MUIVerb = %q, want %q", got, shellMuiRef(dll, idsFdsecOpenVerb))
	}
	if got := mustRegString(t, userClasses+`\`+fdsecProgID+`\shell\open`, ""); got != fdsecOpenVerbLabel {
		t.Errorf("open (Default) = %q, want English fallback %q", got, fdsecOpenVerbLabel)
	}
	for _, g := range []struct {
		rel   string
		items []fdsecMenuItem
	}{
		{`\*\shell\` + fdsecMenuGroupKey, fdsecMenuItems},
		{`\Directory\shell\` + fdsecMenuGroupKey, fdsecFolderMenuItems},
	} {
		if got := mustRegString(t, userClasses+g.rel, "MUIVerb"); got != fdsecMenuGroupLabel {
			t.Errorf("%s MUIVerb = %q, want %q", g.rel, got, fdsecMenuGroupLabel)
		}
		for _, it := range g.items {
			sub := userClasses + g.rel + `\shell\` + it.key
			wantMui := shellMuiRef(dll, it.resID)
			if got := mustRegString(t, sub, "MUIVerb"); got != wantMui {
				t.Errorf("%s MUIVerb = %q, want %q", it.key, got, wantMui)
			}
			if got := mustRegString(t, sub, ""); got != it.label {
				t.Errorf("%s (Default) = %q, want English fallback %q", it.key, got, it.label)
			}
		}
	}
}

// Without FileDOShell.dll (bare `go install` exe), fdsec register falls back to
// the embedded 5-language table picking HKCU GuiLang, else Windows UI language,
// else English.
func TestFdsecRegister_BareExeLocalizesFromGuiLangAndUILanguage(t *testing.T) {
	bareDir := filepath.Join(t.TempDir(), "bare")
	if err := os.MkdirAll(bareDir, 0o755); err != nil {
		t.Fatal(err)
	}
	body, err := os.ReadFile(filedoExe)
	if err != nil {
		t.Fatal(err)
	}
	exe := filepath.Join(bareDir, "filedo.exe")
	if err := os.WriteFile(exe, body, 0o755); err != nil {
		t.Fatal(err)
	}

	writeGuiLang := func(settingsKey, val string) {
		t.Helper()
		k, _, err := registry.CreateKey(registry.CURRENT_USER, settingsKey, registry.SET_VALUE)
		if err != nil {
			t.Fatal(err)
		}
		defer k.Close()
		if err := k.SetStringValue(shellGuiLangValue, val); err != nil {
			t.Fatal(err)
		}
	}

	for _, tc := range []struct {
		name     string
		guiLang  string
		uiLang   string
		wantLang string
	}{
		{"GuiLang overrides UI language", "ru", "de", "ru"},
		{"invalid GuiLang falls through to UI language", "xx", "uk", "uk"},
		{"absent GuiLang uses UI language", "", "fr", "fr"},
		{"unsupported UI language falls back to English", "", "ja", "en"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			seam, userClasses, _ := regSeam(t)
			settingsKey := seam + `\settings`
			if tc.guiLang != "" {
				writeGuiLang(settingsKey, tc.guiLang)
			}
			t.Setenv(shellSettingsKeyEnv, settingsKey)
			t.Setenv(shellUILangEnv, tc.uiLang)
			if out, code := runRegExe(t, exe, t.TempDir(), seam, "fdsec", "register"); code != 0 {
				t.Fatalf("fdsec register exit %d\n%s", code, out)
			}
			dict := shellLocalizedStrings[tc.wantLang]
			if got := mustRegString(t, userClasses+`\`+fdsecProgID, "FriendlyTypeName"); got != dict[idsFdsecType] {
				t.Errorf("FriendlyTypeName = %q, want %q", got, dict[idsFdsecType])
			}
			if got := mustRegString(t, userClasses+`\`+fdsecProgID+`\shell\open`, "MUIVerb"); got != dict[idsFdsecOpenVerb] {
				t.Errorf("open MUIVerb = %q, want %q", got, dict[idsFdsecOpenVerb])
			}
			if got := mustRegString(t, userClasses+`\*\shell\`+fdsecMenuGroupKey, "MUIVerb"); got != fdsecMenuGroupLabel {
				t.Errorf("group MUIVerb = %q, want %q", got, fdsecMenuGroupLabel)
			}
			if got := mustRegString(t, userClasses+`\*\shell\`+fdsecMenuGroupKey+`\shell\10Secure`, "MUIVerb"); got != dict[idsMenuSecure] {
				t.Errorf("10Secure MUIVerb = %q, want %q", got, dict[idsMenuSecure])
			}
			if got := mustRegString(t, userClasses+`\Directory\shell\`+fdsecMenuGroupKey+`\shell\10OpenAssistant`, "MUIVerb"); got != dict[idsMenuOpenAssistant] {
				t.Errorf("10OpenAssistant MUIVerb = %q, want %q", got, dict[idsMenuOpenAssistant])
			}
		})
	}

	for _, tc := range []struct {
		id   uint16
		lang string
		ok   bool
	}{
		{0x0409, "en", true},
		{0x0809, "en", true},
		{0x0419, "ru", true},
		{0x0819, "ru", true},
		{0x0422, "uk", true},
		{0x0407, "de", true},
		{0x0C07, "de", true},
		{0x040C, "fr", true},
		{0x0C0C, "fr", true},
		{0x0411, "", false},
	} {
		got, ok := shellLangFromLANGID(tc.id)
		if got != tc.lang || ok != tc.ok {
			t.Errorf("shellLangFromLANGID(0x%04X) = (%q, %v), want (%q, %v)", tc.id, got, ok, tc.lang, tc.ok)
		}
	}
}
