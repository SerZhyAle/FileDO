//go:build windows

package main

import (
	"errors"
	"fmt"
	"os"
	"unsafe"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"

	"filedo/fdsec"
)

// The Windows half of the Explorer registration. The shape it writes is
// documented once, in fdsec_register.go, because packaging\wix\FileDO.wxs
// writes the same shape for the MSI and the two must stay identical.
//
// Everything here goes through fdsecRegScope, never through a literal hive,
// so the tests can point the whole registration at a scratch key instead of
// the developer's own shell - the same seam discipline the reveal sandbox
// uses (FILEDO_FDSEC_REVEAL_ROOT). The seam moves WHERE it is written and
// nothing else: the key names, the values and the ownership checks are the
// ones a real registration uses.

// fdsecRegRootEnv points the registration at a scratch subkey of HKCU. Tests
// only; unset in every shipped run.
const fdsecRegRootEnv = "FILEDO_FDSEC_REG_ROOT"

// fdsecHasPackageIdentity reports whether this process runs with a package
// identity - the Microsoft Store build, started from its tile or through the
// `filedo` execution alias. GetCurrentPackageFullName answers
// APPMODEL_ERROR_NO_PACKAGE for every process that has none.
func fdsecHasPackageIdentity() bool {
	proc := windows.NewLazySystemDLL("kernel32.dll").NewProc("GetCurrentPackageFullName")
	if proc.Find() != nil {
		return false
	}
	const appmodelErrorNoPackage = 15700
	var n uint32
	r, _, _ := proc.Call(uintptr(unsafe.Pointer(&n)), 0)
	return r != appmodelErrorNoPackage
}

// fdsecPackageFamilyInstalled asks whether any package of the family is
// installed for this user. GetPackagesByPackageFamily with no buffer answers
// with the count alone: ERROR_INSUFFICIENT_BUFFER and a non-zero count when
// there is one, success and zero when there is none. Any other answer, or a
// Windows without the function, is "not installed" - the classic
// registration then proceeds, which is the state that always works.
func fdsecPackageFamilyInstalled(family string) bool {
	proc := windows.NewLazySystemDLL("kernel32.dll").NewProc("GetPackagesByPackageFamily")
	if proc.Find() != nil {
		return false
	}
	name, err := windows.UTF16PtrFromString(family)
	if err != nil {
		return false
	}
	var count, bufLen uint32
	r, _, _ := proc.Call(uintptr(unsafe.Pointer(name)), uintptr(unsafe.Pointer(&count)), 0,
		uintptr(unsafe.Pointer(&bufLen)), 0)
	return windows.Errno(r) == windows.ERROR_INSUFFICIENT_BUFFER && count > 0
}

// fdsecPreviousProgIDValue holds whatever owned .fd-sec before FileDO did, so
// that unregister gives it back rather than leaving the extension orphaned.
const fdsecPreviousProgIDValue = "FileDO.PreviousProgID"

// fdsecOwnerValue is the mark register leaves on every key it creates, and
// the only thing unregister accepts as proof that FileDO wrote them. The
// alternative - recognising our own command line - fails the moment the
// binary is renamed or a later version changes the verb, and failing that way
// means either refusing to clean up after ourselves or deleting a file type
// somebody else owns. A mark cannot be wrong in either direction.
const fdsecOwnerValue = "FileDO.RegisteredBy"

type fdsecRegScope struct {
	hive registry.Key
	base string
	name string
}

func fdsecRegScopeFor(allUsers bool) fdsecRegScope {
	if seam := os.Getenv(fdsecRegRootEnv); seam != "" {
		part := "user"
		if allUsers {
			part = "machine"
		}
		return fdsecRegScope{registry.CURRENT_USER, seam + `\` + part + `\Classes`, "HKCU(test)"}
	}
	if allUsers {
		return fdsecRegScope{registry.LOCAL_MACHINE, `Software\Classes`, "HKLM"}
	}
	return fdsecRegScope{registry.CURRENT_USER, `Software\Classes`, "HKCU"}
}

func (s fdsecRegScope) path(sub string) string {
	if sub == "" {
		return s.base
	}
	return s.base + `\` + sub
}

// setString creates the key if needed and sets one value. name "" is the
// key's default value, which is what a verb label and a command line are.
func (s fdsecRegScope) setString(sub, name, value string) error {
	k, _, err := registry.CreateKey(s.hive, s.path(sub), registry.SET_VALUE|registry.CREATE_SUB_KEY)
	if err != nil {
		return fmt.Errorf("%s\\%s: %w", s.name, s.path(sub), err)
	}
	defer k.Close()
	if err := k.SetStringValue(name, value); err != nil {
		return fmt.Errorf("%s\\%s: %w", s.name, s.path(sub), err)
	}
	return nil
}

// setDWord is setString's numeric twin. Exactly one value in the whole
// registration needs it - CommandFlags, the separator above a menu item -
// and Explorer reads that one as a DWORD or not at all.
func (s fdsecRegScope) setDWord(sub, name string, value uint32) error {
	k, _, err := registry.CreateKey(s.hive, s.path(sub), registry.SET_VALUE|registry.CREATE_SUB_KEY)
	if err != nil {
		return fmt.Errorf("%s\\%s: %w", s.name, s.path(sub), err)
	}
	defer k.Close()
	if err := k.SetDWordValue(name, value); err != nil {
		return fmt.Errorf("%s\\%s: %w", s.name, s.path(sub), err)
	}
	return nil
}

func (s fdsecRegScope) getString(sub, name string) (string, bool) {
	k, err := registry.OpenKey(s.hive, s.path(sub), registry.QUERY_VALUE)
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

// keyExists asks whether the key is there at all. Unregister has to reason
// about the key rather than about its default value: a half-written
// registration, or a foreign one that labels its verb somewhere else, still
// has to be seen and refused rather than silently skipped.
func (s fdsecRegScope) keyExists(sub string) bool {
	k, err := registry.OpenKey(s.hive, s.path(sub), registry.QUERY_VALUE)
	if err != nil {
		return false
	}
	k.Close()
	return true
}

func (s fdsecRegScope) deleteValue(sub, name string) {
	k, err := registry.OpenKey(s.hive, s.path(sub), registry.SET_VALUE)
	if err != nil {
		return
	}
	defer k.Close()
	_ = k.DeleteValue(name)
}

// deleteTree removes a key and everything under it. registry.DeleteKey only
// removes a leaf, so the walk is ours to do; a missing key is success, never
// an error, because unregister has to be safe to run twice.
func (s fdsecRegScope) deleteTree(sub string) error {
	full := s.path(sub)
	k, err := registry.OpenKey(s.hive, full, registry.ENUMERATE_SUB_KEYS|registry.QUERY_VALUE)
	if err != nil {
		if errors.Is(err, registry.ErrNotExist) || os.IsNotExist(err) {
			return nil
		}
		return fmt.Errorf("%s\\%s: %w", s.name, full, err)
	}
	children, err := k.ReadSubKeyNames(-1)
	k.Close()
	if err != nil {
		return fmt.Errorf("%s\\%s: %w", s.name, full, err)
	}
	for _, child := range children {
		if err := s.deleteTree(sub + `\` + child); err != nil {
			return err
		}
	}
	if err := registry.DeleteKey(s.hive, full); err != nil &&
		!errors.Is(err, registry.ErrNotExist) && !os.IsNotExist(err) {
		return fmt.Errorf("%s\\%s: %w", s.name, full, err)
	}
	return nil
}

// fdsecProgIDShellOpen is the key whose presence answers "is FileDO
// registered in this scope" - the command, not the type, because an empty
// type key left by a half-finished removal must not count as a registration.
var fdsecProgIDShellOpen = fdsecProgID + `\shell\open\command`

func fdsecShellRegisteredIn(allUsers bool) (string, bool) {
	return fdsecRegScopeFor(allUsers).getString(fdsecProgIDShellOpen, "")
}

func fdsecScopeToken(allUsers bool) string {
	if allUsers {
		return "all-users"
	}
	return "current-user"
}

// fdsecShellRegister writes the three registrations of SP-0005 9.1.
//
// A per-user registration stands down when the machine already carries one:
// both would be merged into the same Explorer menu and the user would see
// "Secure with FileDO" twice, with no way to tell which copy an uninstall
// will take away.
func fdsecShellRegister(allUsers bool) error {
	scopeTok := fdsecScopeToken(allUsers)
	exe, err := fdsecRegisteredExe()
	if err != nil {
		return fmt.Errorf("cannot resolve this executable's own path: %w", err)
	}
	// SP-0020 D3: the packaged first-level group wins over a classic copy, for
	// this user. A machine-wide copy is still written - it serves every other
	// account on the machine, which the package (installed per user) does not -
	// but it says what this user will see.
	if fam, ok := fdsecPackagedMenuInstalled(); ok {
		if !allUsers {
			fmt.Println("The FileDO package is installed for this user (" + fam + ") and already puts")
			fmt.Println("the File DO.. group in Explorer's menu - nothing written.")
			fmt.Println("A classic copy beside it would show every entry twice. The package's group")
			fmt.Println("goes away with the package; register again after uninstalling it if you")
			fmt.Println("want the classic one.")
			runNumber("entriesAffected", 0)
			runSetData(map[string]interface{}{
				"scope":           scopeTok,
				"entriesAffected": 0,
				"progId":          fdsecProgID,
				"extension":       fdsecExtension,
				"stoodDown":       true,
				"stoodDownReason": "packaged-menu-installed",
			})
			return nil
		}
		fmt.Println("Note: the FileDO package is installed for this user (" + fam + "), so this")
		fmt.Println("account will see the File DO.. group from both. Other accounts see only this one.")
	}
	if !allUsers {
		if cmd, ok := fdsecShellRegisteredIn(true); ok {
			fmt.Println("Already registered for all users on this machine - nothing written.")
			fmt.Println("  " + cmd)
			fmt.Println("A second, per-user copy would show every entry twice. Remove the")
			fmt.Println("machine-wide one first (uninstall FileDO, or run an elevated")
			fmt.Println("`filedo fdsec unregister -all-users`) if you want a per-user copy.")
			runNumber("entriesAffected", 0)
			runSetData(map[string]interface{}{
				"scope":           scopeTok,
				"entriesAffected": 0,
				"progId":          fdsecProgID,
				"extension":       fdsecExtension,
				"stoodDown":       true,
				"stoodDownReason": "all-users-registered",
			})
			return nil
		}
	}

	scope := fdsecRegScopeFor(allUsers)
	if allUsers {
		if err := fdsecRequireWritableScope(scope); err != nil {
			return err
		}
	}
	icon := fdsecRegisteredIcon(exe)
	labels := newShellLabelResolver(exe)
	typeMui, typeDefault := labels.muiAndDefault(idsFdsecType, fdsecTypeLabel)
	openMui, openDefault := labels.muiAndDefault(idsFdsecOpenVerb, fdsecOpenVerbLabel)

	// The extension first, remembering whoever owned it, so unregister can
	// hand it back instead of leaving a file type nobody opens.
	if prev, ok := scope.getString(fdsecExtension, ""); ok && prev != "" && prev != fdsecProgID {
		if err := scope.setString(fdsecExtension, fdsecPreviousProgIDValue, prev); err != nil {
			return err
		}
	}
	groups := []struct {
		path  string
		items []fdsecMenuItem
	}{
		{`*\shell\` + fdsecMenuGroupKey, fdsecMenuItems},
		{`Directory\shell\` + fdsecMenuGroupKey, fdsecFolderMenuItems},
	}
	steps := []struct{ sub, name, value string }{
		{fdsecExtension, "", fdsecProgID},
		{fdsecProgID, "", typeDefault},
		{fdsecProgID, "FriendlyTypeName", typeMui},
		{fdsecProgID, fdsecOwnerValue, exe},
		{fdsecProgID + `\DefaultIcon`, "", fdsecDocumentIcon(exe)},
		{fdsecProgID + `\shell`, "", "open"},
		{fdsecProgID + `\shell\open`, "", openDefault},
		{fdsecProgID + `\shell\open`, "MUIVerb", openMui},
		{fdsecProgID + `\shell\open`, "Icon", icon},
		{fdsecProgIDShellOpen, "", fdsecOpenCommand(exe)},
	}
	// The cascading groups. SubCommands set to an EMPTY string is what
	// turns each key into a sub-menu whose entries are the `shell` subkey
	// below it - the one registry shape that produces a cascade without a
	// shell extension of any kind. A non-empty SubCommands would instead be
	// a list of canonical verb names, which only works for verbs registered
	// machine-wide under their own key, so it is not an option for a
	// per-user registration.
	//
	// Each group's own (Default) value is deliberately NOT written. With
	// SubCommands present a (Default) on the group makes the shell build
	// the sub-menu empty - the arrow is drawn and nothing opens, in
	// Explorer's classic menu and in every file manager that asks the shell
	// for the menu. MUIVerb alone carries the label.
	for _, g := range groups {
		steps = append(steps,
			struct{ sub, name, value string }{g.path, "MUIVerb", fdsecMenuGroupLabel},
			struct{ sub, name, value string }{g.path, "Icon", icon},
			struct{ sub, name, value string }{g.path, "SubCommands", ""},
			struct{ sub, name, value string }{g.path, fdsecOwnerValue, exe},
		)
		for _, it := range g.items {
			sub := g.path + `\shell\` + it.key
			itemMui, itemDefault := labels.muiAndDefault(it.resID, it.label)
			steps = append(steps,
				struct{ sub, name, value string }{sub, "", itemDefault},
				struct{ sub, name, value string }{sub, "MUIVerb", itemMui},
				// One invocation per selected item, which is Q10's "a multi-file
				// selection packs one container per file" said in the only place
				// the shell reads it.
				struct{ sub, name, value string }{sub, "MultiSelectModel", "Player"},
				struct{ sub, name, value string }{sub + `\command`, "", fdsecMenuCommand(exe, it)},
			)
			if it.appliesTo != "" {
				steps = append(steps, struct{ sub, name, value string }{sub, "AppliesTo", it.appliesTo})
			}
			if ico, ok := fdsecMeaningIcon(exe, it.icon); ok {
				steps = append(steps, struct{ sub, name, value string }{sub, "Icon", ico})
			}
		}
	}
	for _, st := range steps {
		if err := scope.setString(st.sub, st.name, st.value); err != nil {
			return fmt.Errorf("registration stopped partway: %w\nrun `filedo fdsec unregister%s` to clear what was written", err,
				map[bool]string{true: " -all-users", false: ""}[allUsers])
		}
	}
	// ECF_SEPARATORBEFORE. It is written after the strings rather than among
	// them so the one numeric value in the registration does not need a
	// second field in the table above.
	const ecfSeparatorBefore = 0x20
	for _, g := range groups {
		for _, it := range g.items {
			if !it.separator {
				continue
			}
			if err := scope.setDWord(g.path+`\shell\`+it.key, "CommandFlags", ecfSeparatorBefore); err != nil {
				return err
			}
		}
	}

	// An earlier build put the product mark on every entry (SP-0016 T8). An
	// exe without the icons folder writes no Icon, so the old value is taken
	// away rather than left standing for a meaning.
	for _, g := range groups {
		for _, it := range g.items {
			if _, ok := fdsecMeaningIcon(exe, it.icon); !ok {
				scope.deleteValue(g.path+`\shell\`+it.key, "Icon")
			}
		}
		// An earlier build wrote a (Default) on the group, which is what made the
		// sub-menu open empty. Writing the new shape over the old one does not
		// remove it, so a re-register takes it away.
		scope.deleteValue(g.path, "")
	}

	// The first shape's single verb, and the document type's second verb,
	// are both retired. A machine that still carries them would show the old
	// entry beside the new group, so a re-register takes them away - but
	// only when FileDO's own mark is on them.
	fdsecRemoveRetiredKeys(scope)

	fdsecNotifyAssociationsChanged()
	menuCount := len(fdsecMenuItems) + len(fdsecFolderMenuItems)
	entriesAffected := menuCount + 2 // file + folder menu items + .fd-sec extension + ProgID
	runNumber("entriesAffected", entriesAffected)
	runNumber("menuEntries", menuCount)
	runSetData(map[string]interface{}{
		"scope":           scopeTok,
		"entriesAffected": entriesAffected,
		"menuEntries":     menuCount,
		"progId":          fdsecProgID,
		"extension":       fdsecExtension,
		"stoodDown":       false,
	})
	fdsecRegisterReport(allUsers, exe)
	if allUsers {
		fdsecWarnPerUserCopy()
	}
	return nil
}

// fdsecWarnPerUserCopy reports a per-user registration left behind by an
// earlier `filedo fdsec register` (a portable or winget install) under this
// account. The shell merges both scopes and the per-user one wins, so the menu
// keeps running whatever exe that copy names - often one that no longer
// exists - while the machine-wide copy looks installed (FDSEC-17). It is
// reported, not removed: an elevated run's HKCU may be another account's, and
// removal stays by mark, by the account that owns it.
func fdsecWarnPerUserCopy() {
	if cmd, ok := fdsecShellRegisteredIn(false); ok {
		fmt.Println("Note: this account also has a per-user FileDO registration, and it takes")
		fmt.Println("precedence over the machine-wide one in Explorer:")
		fmt.Println("  " + cmd)
		fmt.Println("Remove it with `filedo fdsec unregister` (without -all-users), run as this account.")
	}
}

// fdsecShellUnregister removes exactly what fdsecShellRegister wrote, and
// only if FileDO still owns it. A document type that now points at another
// program belongs to that program: taking it away would break an association
// this command never made.
func fdsecShellUnregister(allUsers bool) error {
	scope := fdsecRegScopeFor(allUsers)
	if allUsers {
		if err := fdsecRequireWritableScope(scope); err != nil {
			return err
		}
	}
	removed := 0

	group := `*\shell\` + fdsecMenuGroupKey
	folderGroup := `Directory\shell\` + fdsecMenuGroupKey
	if scope.keyExists(fdsecProgID) {
		if err := scope.requireOurs(fdsecProgID, fdsecProgIDShellOpen); err != nil {
			return err
		}
	}
	if scope.keyExists(group) {
		if err := scope.requireOurs(group, group+`\shell\`+fdsecMenuItems[0].key+`\command`); err != nil {
			return err
		}
	}
	if scope.keyExists(folderGroup) {
		if err := scope.requireOurs(folderGroup, folderGroup+`\shell\`+fdsecFolderMenuItems[0].key+`\command`); err != nil {
			return err
		}
	}
	// The extension goes back to its previous owner when there was one.
	if owner, ok := scope.getString(fdsecExtension, ""); ok && owner == fdsecProgID {
		if prev, had := scope.getString(fdsecExtension, fdsecPreviousProgIDValue); had && prev != "" {
			if err := scope.setString(fdsecExtension, "", prev); err != nil {
				return err
			}
			scope.deleteValue(fdsecExtension, fdsecPreviousProgIDValue)
			fmt.Printf("%s handed back to %s.\n", fdsecExtension, prev)
		} else if err := scope.deleteTree(fdsecExtension); err != nil {
			return err
		}
		removed++
	}
	if scope.keyExists(fdsecProgID) {
		if err := scope.deleteTree(fdsecProgID); err != nil {
			return err
		}
		removed++
	}
	if scope.keyExists(group) {
		if err := scope.deleteTree(group); err != nil {
			return err
		}
		removed++
	}
	if scope.keyExists(folderGroup) {
		if err := scope.deleteTree(folderGroup); err != nil {
			return err
		}
		removed++
	}
	// The retired single verb, for a machine that was registered by an
	// earlier version and never re-registered since.
	legacy := `*\shell\` + fdsecSecureVerbKey
	if scope.keyExists(legacy) {
		if err := scope.requireOurs(legacy, legacy+`\command`); err != nil {
			return err
		}
		if err := scope.deleteTree(legacy); err != nil {
			return err
		}
		removed++
	}

	fdsecNotifyAssociationsChanged()
	runNumber("entriesAffected", removed)
	runSetData(map[string]interface{}{
		"scope":           fdsecScopeToken(allUsers),
		"entriesAffected": removed,
		"progId":          fdsecProgID,
		"extension":       fdsecExtension,
	})
	if allUsers {
		defer fdsecWarnPerUserCopy()
	}
	if removed == 0 {
		fmt.Printf("Nothing to remove for %s - FileDO is not registered there.\n", fdsecScopeWord(allUsers))
		return nil
	}
	fmt.Printf("Removed the FileDO Explorer entries for %s.\n", fdsecScopeWord(allUsers))
	if !allUsers {
		if _, ok := fdsecShellRegisteredIn(true); ok {
			fmt.Println("A machine-wide registration is still in place (it came with the installer).")
		}
	}
	return nil
}

// fdsecRemoveRetiredKeys takes away the two entries the first shape wrote and
// this one no longer does: the single "Secure with FileDO" verb on all files,
// and "Unsecure here" on the document type. Both are now inside the group.
//
// It is called from register rather than from unregister because that is when
// the damage would show: an upgrade that only added the group would leave the
// old entry sitting next to it, saying the same thing in fewer words. A key
// without FileDO's mark is left alone, exactly as unregister leaves it.
func fdsecRemoveRetiredKeys(scope fdsecRegScope) {
	legacy := `*\shell\` + fdsecSecureVerbKey
	if scope.keyExists(legacy) {
		if owner, ok := scope.getString(legacy, fdsecOwnerValue); ok && owner != "" {
			if err := scope.deleteTree(legacy); err == nil {
				fmt.Printf("Removed the retired \"Secure with FileDO\" entry - it is now inside the group.\n")
			}
		}
	}
	retiredVerb := fdsecProgID + `\shell\` + fdsecUnsecureVerbKey
	if scope.keyExists(retiredVerb) {
		if err := scope.deleteTree(retiredVerb); err == nil {
			fmt.Printf("Removed the retired \"Unsecure here\" entry on %s - it is now inside the group.\n", fdsecExtension)
		}
	}
}

// requireOurs passes only when the key carries the mark register leaves, and
// otherwise reports who does hold it - quoting the command line, because that
// is the sentence a user needs to decide whether to overrule this by hand.
func (s fdsecRegScope) requireOurs(key, commandKey string) error {
	if owner, ok := s.getString(key, fdsecOwnerValue); ok && owner != "" {
		return nil
	}
	held, _ := s.getString(commandKey, "")
	if held == "" {
		held = "(no command)"
	}
	return fmt.Errorf("%s\\%s carries no FileDO registration mark and runs %q - refusing to remove an entry FileDO did not write",
		s.name, s.path(key), held)
}

// fdsecRequireWritableScope turns the raw access-denied into the sentence
// that says what to do about it. -all-users writes under HKLM, and an
// elevation refusal is the expected outcome of running it from an ordinary
// console, not a defect.
func fdsecRequireWritableScope(scope fdsecRegScope) error {
	err := scope.writeDenied()
	if err == nil {
		return nil
	}
	return fmt.Errorf("%w: writing the machine-wide registration needs an elevated console (%s\\%s: %v)\nwithout -all-users the same entries are written for this user only",
		fdsec.ErrUnsupported, scope.name, scope.path(""), err)
}

// writeDenied is the raw answer to "can this scope be written": nil when it
// can, the registry's own error when it cannot. Each document type's command
// (fdsec register, vd register) words the refusal in its own exit class.
func (s fdsecRegScope) writeDenied() error {
	k, _, err := registry.CreateKey(s.hive, s.path(""), registry.CREATE_SUB_KEY)
	if err != nil {
		return err
	}
	k.Close()
	return nil
}

// fdsecNotifyAssociationsChanged tells the running Explorer that file
// associations moved. Without it the new entries appear only after a sign-out,
// and the user reasonably concludes the command did nothing.
func fdsecNotifyAssociationsChanged() {
	const (
		shcneAssocChanged = 0x08000000
		shcnfIDList       = 0x0000
	)
	proc := windows.NewLazySystemDLL("shell32.dll").NewProc("SHChangeNotify")
	if err := proc.Find(); err != nil {
		return
	}
	_, _, _ = proc.Call(uintptr(shcneAssocChanged), uintptr(shcnfIDList), 0, 0)
}
