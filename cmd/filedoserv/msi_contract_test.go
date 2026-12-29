package main

import (
	"encoding/xml"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

const (
	expectedServiceUpgradeCode = "2443e439-e2cd-4caa-898c-748881eb2a14"
	mainFileDOUpgradeCode      = "4d6b3b1f-7c8e-4a25-9f1d-8e3b2c5a7d91"
	mainBundleUpgradeCode      = "033d2348-b26c-477f-8885-c68d9cfff47f"
)

type serviceWxs struct {
	Package struct {
		Name         string `xml:"Name,attr"`
		Version      string `xml:"Version,attr"`
		UpgradeCode  string `xml:"UpgradeCode,attr"`
		Scope        string `xml:"Scope,attr"`
		MajorUpgrade struct {
			MigrateFeatures string `xml:"MigrateFeatures,attr"`
		} `xml:"MajorUpgrade"`
		Properties []struct {
			ID              string `xml:"Id,attr"`
			Secure          string `xml:"Secure,attr"`
			DirectorySearch *struct {
				Path       string `xml:"Path,attr"`
				FileSearch struct {
					Name string `xml:"Name,attr"`
				} `xml:"FileSearch"`
			} `xml:"DirectorySearch"`
		} `xml:"Property"`
		CustomActions []struct {
			ID          string `xml:"Id,attr"`
			Property    string `xml:"Property,attr"`
			Value       string `xml:"Value,attr"`
			BinaryRef   string `xml:"BinaryRef,attr"`
			DllEntry    string `xml:"DllEntry,attr"`
			Execute     string `xml:"Execute,attr"`
			Impersonate string `xml:"Impersonate,attr"`
			Return      string `xml:"Return,attr"`
		} `xml:"CustomAction"`
		SetProperties []struct {
			ID        string `xml:"Id,attr"`
			Value     string `xml:"Value,attr"`
			Before    string `xml:"Before,attr"`
			Sequence  string `xml:"Sequence,attr"`
			Condition string `xml:"Condition,attr"`
		} `xml:"SetProperty"`
		InstallExecuteSequence struct {
			Customs []struct {
				Action    string `xml:"Action,attr"`
				Before    string `xml:"Before,attr"`
				After     string `xml:"After,attr"`
				Condition string `xml:"Condition,attr"`
			} `xml:"Custom"`
		} `xml:"InstallExecuteSequence"`
		WixUI struct {
			ID string `xml:"Id,attr"`
		} `xml:"WixUI"`
		UIRef struct {
			ID string `xml:"Id,attr"`
		} `xml:"UIRef"`
		StandardDirectory struct {
			ID        string `xml:"Id,attr"`
			Directory struct {
				ID   string `xml:"Id,attr"`
				Name string `xml:"Name,attr"`
			} `xml:"Directory"`
		} `xml:"StandardDirectory"`
		Features []serviceWxsFeature `xml:"Feature"`
	} `xml:"Package"`
	Fragments []struct {
		Components []struct {
			ID             string `xml:"Id,attr"`
			Directory      string `xml:"Directory,attr"`
			Guid           string `xml:"Guid,attr"`
			ServiceControl *struct {
				Name   string `xml:"Name,attr"`
				Stop   string `xml:"Stop,attr"`
				Wait   string `xml:"Wait,attr"`
				Remove string `xml:"Remove,attr"`
			} `xml:"ServiceControl"`
			RegistryValues []struct {
				Root string `xml:"Root,attr"`
				Key  string `xml:"Key,attr"`
				Name string `xml:"Name,attr"`
			} `xml:"RegistryValue"`
		} `xml:"Component"`
	} `xml:"Fragment"`
}

type serviceWxsFeature struct {
	ID          string              `xml:"Id,attr"`
	Level       string              `xml:"Level,attr"`
	AllowAbsent string              `xml:"AllowAbsent,attr"`
	Features    []serviceWxsFeature `xml:"Feature"`
}

type serviceWxl struct {
	Culture string `xml:"Culture,attr"`
	Strings []struct {
		ID    string `xml:"Id,attr"`
		Value string `xml:"Value,attr"`
	} `xml:"String"`
}

func readRepoFile(t *testing.T, rel string) string {
	t.Helper()
	data, err := os.ReadFile(filepath.Join("..", "..", rel))
	if err != nil {
		t.Fatalf("read %s: %v", rel, err)
	}
	return string(data)
}

func parseServiceWxs(t *testing.T) serviceWxs {
	t.Helper()
	raw := readRepoFile(t, filepath.Join("packaging", "filedoserv", "FileDOServ.wxs"))
	var doc serviceWxs
	if err := xml.Unmarshal([]byte(raw), &doc); err != nil {
		t.Fatalf("parse FileDOServ.wxs: %v", err)
	}
	return doc
}

func TestFileDOServMSIIdentityAndAssetNaming(t *testing.T) {
	doc := parseServiceWxs(t)
	pkg := doc.Package

	if !strings.EqualFold(pkg.UpgradeCode, expectedServiceUpgradeCode) {
		t.Errorf("UpgradeCode = %q, want frozen %q", pkg.UpgradeCode, expectedServiceUpgradeCode)
	}
	for _, other := range []string{mainFileDOUpgradeCode, mainBundleUpgradeCode} {
		if strings.EqualFold(pkg.UpgradeCode, other) {
			t.Errorf("UpgradeCode %q collides with main FileDO anchor %q", pkg.UpgradeCode, other)
		}
	}
	if pkg.Scope != "perMachine" {
		t.Errorf("Scope = %q, want perMachine", pkg.Scope)
	}
	if pkg.MajorUpgrade.MigrateFeatures != "yes" {
		t.Errorf("MajorUpgrade MigrateFeatures = %q, want yes", pkg.MajorUpgrade.MigrateFeatures)
	}
	if pkg.StandardDirectory.ID != "ProgramFiles64Folder" || pkg.StandardDirectory.Directory.Name != "FileDO Service" {
		t.Errorf("install directory = %s\\%s, want ProgramFiles64Folder\\FileDO Service",
			pkg.StandardDirectory.ID, pkg.StandardDirectory.Directory.Name)
	}
	if pkg.WixUI.ID != "WixUI_FeatureTree" && pkg.UIRef.ID != "WixUI_FeatureTree" {
		t.Errorf("expected WixUI_FeatureTree reference, got ui:WixUI=%q UIRef=%q", pkg.WixUI.ID, pkg.UIRef.ID)
	}

	builder := readRepoFile(t, filepath.Join("scripts", "build-filedoserv-installer.ps1"))
	for _, needle := range []string{
		`FileDOServ-$Version-x64.msi`,
		`$msiPath.sha256`,
		`WixToolset.UI.wixext`,
		`WixToolset.Util.wixext`,
		`packaging/wix/installer-version.ps1`,
		`Get-MsiProductVersion`,
		`build-filedoserv.ps1`,
	} {
		if !strings.Contains(builder, needle) {
			t.Errorf("build-filedoserv-installer.ps1 missing %q", needle)
		}
	}
	if strings.Contains(builder, "WixToolset.BootstrapperApplications.wixext") {
		t.Errorf("build-filedoserv-installer.ps1 must build a standalone MSI, not a Burn bundle")
	}

	sampleAsset := "FileDOServ-2612271900-x64.msi"
	for _, landingRe := range []*regexp.Regexp{
		regexp.MustCompile(`(?i)-setup\.exe$`),
		regexp.MustCompile(`(?i)-windows-x64\.msi$`),
	} {
		if landingRe.MatchString(sampleAsset) {
			t.Errorf("asset name %q collides with landing-page regex %s", sampleAsset, landingRe)
		}
	}
}

func TestFileDOServMSIFeaturesAndComponents(t *testing.T) {
	doc := parseServiceWxs(t)
	if len(doc.Package.Features) != 1 {
		t.Fatalf("expected 1 top-level feature, got %d", len(doc.Package.Features))
	}
	core := doc.Package.Features[0]
	if core.ID != "ServiceCore" || core.Level != "1" || core.AllowAbsent != "no" {
		t.Errorf("ServiceCore = %+v, want Id=ServiceCore Level=1 AllowAbsent=no", core)
	}
	children := make(map[string]serviceWxsFeature)
	for _, f := range core.Features {
		children[f.ID] = f
	}
	for _, id := range []string{"HistoryRecording", "AdminQueries"} {
		f, ok := children[id]
		if !ok {
			t.Errorf("missing optional feature %s under ServiceCore", id)
			continue
		}
		if f.Level != "1000" || f.AllowAbsent != "yes" {
			t.Errorf("feature %s = %+v, want Level=1000 AllowAbsent=yes (off by default)", id, f)
		}
	}

	uuidRe := regexp.MustCompile(`(?i)^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$`)
	seenGUIDs := map[string]string{strings.ToLower(doc.Package.UpgradeCode): "UpgradeCode"}
	foundServiceControl := false
	for _, frag := range doc.Fragments {
		for _, comp := range frag.Components {
			if !uuidRe.MatchString(comp.Guid) {
				t.Errorf("component %s has non-fixed GUID %q", comp.ID, comp.Guid)
			}
			key := strings.ToLower(comp.Guid)
			if prev, dup := seenGUIDs[key]; dup {
				t.Errorf("component %s reuses GUID %s from %s", comp.ID, comp.Guid, prev)
			}
			seenGUIDs[key] = comp.ID

			if sc := comp.ServiceControl; sc != nil {
				foundServiceControl = true
				if sc.Name != "FileDOServ" || sc.Stop != "both" || sc.Wait != "yes" || sc.Remove != "" {
					t.Errorf("ServiceControl = %+v, want Name=FileDOServ Stop=both Wait=yes Remove=\"\"", sc)
				}
			}
			for _, rv := range comp.RegistryValues {
				if rv.Root == "HKLM" && strings.EqualFold(rv.Key, `Software\FileDO`) {
					t.Errorf("component %s writes to main anchor HKLM\\Software\\FileDO", comp.ID)
				}
			}
		}
	}
	if !foundServiceControl {
		t.Errorf("missing ServiceControl for FileDOServ")
	}
}

func TestFileDOServMSIAppSearchAndCustomActions(t *testing.T) {
	doc := parseServiceWxs(t)
	pkg := doc.Package

	props := make(map[string]int)
	foundExistingConfig := false
	foundSecureAccount := false
	for i, p := range pkg.Properties {
		props[p.ID] = i
		if p.ID == "ACCOUNT" && p.Secure == "yes" {
			foundSecureAccount = true
		}
		if p.ID == "EXISTINGCONFIG" {
			foundExistingConfig = true
			if p.Secure != "yes" {
				t.Errorf("EXISTINGCONFIG must be Secure=yes")
			}
			ds := p.DirectorySearch
			if ds == nil || ds.Path != `[CommonAppDataFolder]FileDO Service` || ds.FileSearch.Name != "config.json" {
				t.Errorf("EXISTINGCONFIG AppSearch = %+v, want [CommonAppDataFolder]FileDO Service\\config.json", ds)
			}
		}
	}
	if !foundExistingConfig {
		t.Errorf("missing EXISTINGCONFIG AppSearch property")
	}
	if !foundSecureAccount {
		t.Errorf("missing Secure=yes ACCOUNT property")
	}

	cas := make(map[string]struct {
		property, value, binaryRef, dllEntry, execute, impersonate, ret string
	})
	for _, ca := range pkg.CustomActions {
		cas[ca.ID] = struct {
			property, value, binaryRef, dllEntry, execute, impersonate, ret string
		}{ca.Property, ca.Value, ca.BinaryRef, ca.DllEntry, ca.Execute, ca.Impersonate, ca.Return}
	}

	for id, want := range map[string]struct{ prop, val string }{
		"InitUserDomain":               {"USERDOMAIN", "[%USERDOMAIN]"},
		"SetServiceAccountFromAccount": {"SERVICEACCOUNT", "[ACCOUNT]"},
		"SetServiceAccountFromDomain":  {"SERVICEACCOUNT", `[USERDOMAIN]\[LogonUser]`},
		"SetServiceAccountFromUser":    {"SERVICEACCOUNT", "[LogonUser]"},
	} {
		ca, ok := cas[id]
		if !ok {
			t.Errorf("missing immediate custom action %s", id)
			continue
		}
		if ca.execute != "immediate" || ca.property != want.prop || ca.value != want.val {
			t.Errorf("%s = %+v, want immediate %s=%q", id, ca, want.prop, want.val)
		}
	}

	setProps := make(map[string]struct{ val, before, seq, cond string })
	for _, sp := range pkg.SetProperties {
		setProps[sp.ID] = struct{ val, before, seq, cond string }{sp.Value, sp.Before, sp.Sequence, sp.Condition}
		if strings.Contains(sp.Condition, "%") {
			t.Errorf("SetProperty %s condition %q contains invalid %% env syntax", sp.ID, sp.Condition)
		}
	}

	seq := make(map[string]struct{ before, after, cond string })
	for _, c := range pkg.InstallExecuteSequence.Customs {
		seq[c.Action] = struct{ before, after, cond string }{c.Before, c.After, c.Condition}
		if strings.Contains(c.Condition, "%") {
			t.Errorf("InstallExecuteSequence %s condition %q contains invalid %% env syntax", c.Action, c.Condition)
		}
	}

	for _, id := range []string{
		"FileDOServInstallFresh",
		"FileDOServInstallPreserve",
		"FileDOServInstallModify",
		"FileDOServUninstall",
	} {
		ca, ok := cas[id]
		if !ok {
			t.Errorf("missing deferred custom action %s", id)
			continue
		}
		if ca.binaryRef != "Wix4UtilCA_X64" || ca.dllEntry != "WixQuietExec64" ||
			ca.execute != "deferred" || ca.impersonate != "no" || ca.ret != "check" {
			t.Errorf("%s = %+v, want deferred Impersonate=no Return=check Wix4UtilCA_X64/WixQuietExec64", id, ca)
		}
	}

	// Fresh install must pass --account and feature flags.
	if sp := setProps["FileDOServInstallFresh"]; !strings.Contains(sp.val, `--account "[SERVICEACCOUNT]"`) ||
		!strings.Contains(sp.val, "[HISTARG]") || !strings.Contains(sp.val, "[ADMINARG]") ||
		!strings.Contains(sp.cond, "NOT EXISTINGCONFIG") {
		t.Errorf("FileDOServInstallFresh SetProperty = %+v", sp)
	}
	// Upgrade / plain-exe takeover must invoke plain `install` with zero flag overrides.
	if sp := setProps["FileDOServInstallPreserve"]; sp.val != `"[INSTALLFOLDER]filedoserv.exe" install` ||
		!strings.Contains(sp.cond, "EXISTINGCONFIG") || !strings.Contains(sp.cond, "NOT Installed") {
		t.Errorf("FileDOServInstallPreserve SetProperty = %+v", sp)
	}
	// Explicit Modify passes only toggled arguments.
	if sp := setProps["FileDOServInstallModify"]; sp.val != `"[INSTALLFOLDER]filedoserv.exe" install[ACCOUNTARG][HISTARG][ADMINARG]` ||
		!strings.Contains(sp.cond, "EXISTINGCONFIG") || !strings.Contains(sp.cond, "Installed") {
		t.Errorf("FileDOServInstallModify SetProperty = %+v", sp)
	}
	// Uninstall must run before RemoveFiles and be guarded by NOT UPGRADINGPRODUCTCODE.
	if sp := setProps["FileDOServUninstall"]; sp.val != `"[INSTALLFOLDER]filedoserv.exe" uninstall` ||
		!strings.Contains(sp.cond, `REMOVE~="ALL"`) || !strings.Contains(sp.cond, "NOT UPGRADINGPRODUCTCODE") {
		t.Errorf("FileDOServUninstall SetProperty = %+v", sp)
	}
	if s := seq["FileDOServUninstall"]; s.before != "RemoveFiles" ||
		!strings.Contains(s.cond, `REMOVE~="ALL"`) || !strings.Contains(s.cond, "NOT UPGRADINGPRODUCTCODE") {
		t.Errorf("FileDOServUninstall sequence = %+v, want Before=RemoveFiles guarded by NOT UPGRADINGPRODUCTCODE", s)
	}
	for _, id := range []string{"FileDOServInstallFresh", "FileDOServInstallPreserve", "FileDOServInstallModify"} {
		if s := seq[id]; s.after != "InstallFiles" || s.cond != setProps[id].cond {
			t.Errorf("%s sequence = %+v, want After=InstallFiles and matching condition %q", id, s, setProps[id].cond)
		}
	}
	if s := seq["InitUserDomain"]; s.after != "MigrateFeatureStates" {
		t.Errorf("InitUserDomain sequence = %+v, want After=MigrateFeatureStates", s)
	}
}

func TestFileDOServWxlLocalization(t *testing.T) {
	raw := readRepoFile(t, filepath.Join("packaging", "filedoserv", "FileDOServ.en-us.wxl"))
	var doc serviceWxl
	if err := xml.Unmarshal([]byte(raw), &doc); err != nil {
		t.Fatalf("parse FileDOServ.en-us.wxl: %v", err)
	}
	if doc.Culture != "en-US" {
		t.Errorf("Culture = %q, want en-US", doc.Culture)
	}
	var all strings.Builder
	ids := make(map[string]bool)
	for _, s := range doc.Strings {
		ids[s.ID] = true
		all.WriteString(s.Value)
		all.WriteByte('\n')
	}
	for _, id := range []string{
		"WelcomeDlgTitle", "WelcomeDlgDescription",
		"CustomizeDlgTitle", "CustomizeDlgDescription",
		"VerifyReadyDlgInstallText", "ExitDialogTitle", "ExitDialogDescription",
	} {
		if !ids[id] {
			t.Errorf("missing WixUI localization string %s", id)
		}
	}
	text := all.String()
	for _, needle := range []string{"FileDOServ", "LocalSystem", "history", "Apps and features"} {
		if !strings.Contains(text, needle) {
			t.Errorf("FileDOServ.en-us.wxl text missing %q", needle)
		}
	}
}
