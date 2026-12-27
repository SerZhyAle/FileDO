package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestCheckupReportPrivacyAndEscaping(t *testing.T) {
	profilePath := `C:\Users\AliceExample\Documents\Return`
	userName := "AliceExample"
	computerName := "ALICEWORKSTATION"
	domainUser := `CORP\AliceExample`
	markupModel := `Acme USB <script>alert("xss")</script> <img src=x onerror=alert(1)>`

	t.Setenv("USERPROFILE", `C:\Users\AliceExample`)
	t.Setenv("USERNAME", userName)
	t.Setenv("COMPUTERNAME", computerName)
	t.Setenv("USERDOMAIN", "CORP")

	r := checkupReport{
		Date:            time.Date(2026, 12, 24, 6, 30, 0, 0, time.UTC).Format(time.RFC3339),
		DriveLetter:     `E:\Users\AliceExample\Desktop`,
		VolumeLabel:     "WarrantyStick " + profilePath,
		Mode:            "full",
		Verdict:         string(checkupFake),
		Reason:          "capacity mismatch recorded for " + domainUser + " on " + computerName + " at " + profilePath,
		Model:           markupModel + " " + profilePath,
		SerialNumber:    "SN-1234-<b>5</b>",
		AdvertisedBytes: uint64(64 * capGiB),
		VerifiedBytes:   8 * capGiB,
		WriteMBps:       12.4,
		ReadMBps:        31.8,
		HealthSummary:   "not reported by this bridge (" + userName + ")",
	}

	txt := renderCheckupText(r)
	htmlOut, err := renderCheckupHTML(r)
	if err != nil {
		t.Fatalf("renderCheckupHTML: %v", err)
	}

	for name, out := range map[string]string{"txt": txt, "html": htmlOut} {
		for _, secret := range []string{profilePath, `C:\Users\AliceExample`, userName, computerName, domainUser, `E:\Users\`, "Desktop"} {
			if strings.Contains(out, secret) {
				t.Errorf("%s leaked %q:\n%s", name, secret, out)
			}
		}
		for _, want := range []string{
			"2026-12-24 06:30:00 UTC",
			"E:",
			"WarrantyStick",
			"full",
			"Fake capacity",
			"64.00 GB",
			"8.00 GB",
			"12.4 MB/s",
			"31.8 MB/s",
			"not reported by this bridge",
		} {
			if !strings.Contains(out, want) {
				t.Errorf("%s missing %q:\n%s", name, want, out)
			}
		}
	}

	// HTML must escape all device-supplied markup and load nothing from the network.
	for _, unescaped := range []string{
		`<script>`,
		`</script>`,
		`<img src=x`,
		`<b>5</b>`,
	} {
		if strings.Contains(htmlOut, unescaped) {
			t.Errorf("html contains unescaped markup %q:\n%s", unescaped, htmlOut)
		}
	}
	for _, escaped := range []string{
		`&lt;script&gt;alert(&#34;xss&#34;)&lt;/script&gt;`,
		`&lt;img src=x onerror=alert(1)&gt;`,
		`SN-1234-&lt;b&gt;5&lt;/b&gt;`,
	} {
		if !strings.Contains(htmlOut, escaped) {
			t.Errorf("html missing escaped markup %q:\n%s", escaped, htmlOut)
		}
	}
	for _, netRef := range []string{"http://", "https://", "<link", "<script", "<img", "url("} {
		if strings.Contains(strings.ToLower(htmlOut), netRef) {
			t.Errorf("html contains network/active reference %q:\n%s", netRef, htmlOut)
		}
	}
	if !strings.Contains(htmlOut, "default-src 'none'") {
		t.Errorf("html missing offline Content-Security-Policy")
	}
}

func TestWriteCheckupReportFormatsAndNoReplace(t *testing.T) {
	dir := t.TempDir()
	r := buildCheckupReport(
		time.Date(2026, 12, 24, 7, 0, 0, 0, time.UTC),
		`Q:\`,
		"quick",
		DeviceInfo{VolumeName: "TestDrive", DiskModel: "USB Stick", DiskSerialNumber: "S1", TotalBytes: uint64(16 * capGiB)},
		speedTestResult{WriteMBps: 20.5, ReadMBps: 40.2},
		capGiB,
		checkupUnverified,
		"quick sample only",
	)

	txtPath := filepath.Join(dir, "report.txt")
	if err := writeCheckupReport(txtPath, r); err != nil {
		t.Fatalf("write txt: %v", err)
	}
	if got, err := os.ReadFile(txtPath); err != nil || !strings.Contains(string(got), "USB Stick") {
		t.Fatalf("read txt: %v %q", err, string(got))
	}

	// Refuse to overwrite an existing file.
	if err := validateCheckupReportPath(txtPath); err == nil {
		t.Errorf("validateCheckupReportPath accepted existing file")
	}
	if err := writeCheckupReport(txtPath, r); err == nil {
		t.Errorf("writeCheckupReport overwrote existing file")
	}

	htmlPath := filepath.Join(dir, "report.html")
	if err := writeCheckupReport(htmlPath, r); err != nil {
		t.Fatalf("write html: %v", err)
	}
	if got, err := os.ReadFile(htmlPath); err != nil || !strings.Contains(string(got), "<!DOCTYPE html>") {
		t.Fatalf("read html: %v", err)
	}

	for _, bad := range []string{"", "report.json", "report.md", "report"} {
		if err := validateCheckupReportPath(filepath.Join(dir, bad)); err == nil {
			t.Errorf("validateCheckupReportPath accepted %q", bad)
		}
	}
}

func TestCheckupReportCard(t *testing.T) {
	path := filepath.Join(t.TempDir(), "run"+checkupCardExt)
	r := checkupReport{DriveLetter: "E:", Verdict: string(checkupUnverified), Mode: "quick", Model: "Stick"}
	if err := writeCheckupReport(path, r); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var card map[string]interface{}
	if err := json.Unmarshal(data, &card); err != nil {
		t.Fatal(err)
	}
	if card["verdict"] != string(checkupUnverified) || card["model"] != "Stick" ||
		card["reportText"] != renderCheckupText(r) || card["reportHtml"] == "" || card["stopped"] != false {
		t.Fatalf("card = %v", card)
	}
}

func TestCheckupHTMLEscapingEdgeCases(t *testing.T) {
	var b strings.Builder
	writeCheckupHTMLEscaped(&b, "a&b<c>d\"e'f+g\x00Юникод")
	want := "a&amp;b&lt;c&gt;d&#34;e&#39;f&#43;g\uFFFDЮникод"
	if got := b.String(); got != want {
		t.Fatalf("writeCheckupHTMLEscaped = %q, want %q", got, want)
	}

	r := checkupReport{
		Date:         "2026-12-27T08:00:00Z",
		DriveLetter:  "F:",
		VolumeLabel:  "A&B's + \"Disk\" <1>",
		Mode:         "quick",
		Verdict:      string(checkupUnverified),
		Reason:       "x+y & 'quoted'",
		Model:        "USB 3.2 + Gen2",
		SerialNumber: "S&1",
	}
	htmlOut, err := renderCheckupHTML(r)
	if err != nil {
		t.Fatalf("renderCheckupHTML: %v", err)
	}
	for _, wantSub := range []string{
		"<p class=\"subtitle\">Target: F: (A&amp;B&#39;s &#43; &#34;Disk&#34; &lt;1&gt;) &middot; 2026-12-27 08:00:00 UTC</p>",
		"<span>x&#43;y &amp; &#39;quoted&#39;</span>",
		"<tr><th>Model</th><td>USB 3.2 &#43; Gen2</td></tr>",
		"<tr><th>Serial number</th><td>S&amp;1</td></tr>",
	} {
		if !strings.Contains(htmlOut, wantSub) {
			t.Errorf("html missing %q:\n%s", wantSub, htmlOut)
		}
	}
}
