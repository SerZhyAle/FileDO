package main

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"
)

// checkupReport is the single value behind both the JSON answer (`data.checkup`)
// and the shareable .txt / .html reports (FILEDO-1291).
type checkupReport struct {
	Date            string               `json:"date"`
	DriveLetter     string               `json:"driveLetter"`
	VolumeLabel     string               `json:"volumeLabel"`
	Mode            string               `json:"mode"`
	Verdict         string               `json:"verdict"`
	Reason          string               `json:"reason"`
	Model           string               `json:"model"`
	SerialNumber    string               `json:"serialNumber"`
	AdvertisedBytes uint64               `json:"advertisedBytes"`
	VerifiedBytes   int64                `json:"verifiedBytes"`
	WriteMBps       float64              `json:"writeMBps"`
	ReadMBps        float64              `json:"readMBps"`
	HealthSummary   string               `json:"healthSummary"`
	Health          *DriveHealthCounters `json:"health"`
}

func (r checkupReport) toJSONMap() map[string]interface{} {
	return map[string]interface{}{
		"date":            r.Date,
		"driveLetter":     r.DriveLetter,
		"volumeLabel":     r.VolumeLabel,
		"verdict":         r.Verdict,
		"reason":          r.Reason,
		"mode":            r.Mode,
		"model":           r.Model,
		"serialNumber":    r.SerialNumber,
		"advertisedBytes": r.AdvertisedBytes,
		"verifiedBytes":   r.VerifiedBytes,
		"writeMBps":       r.WriteMBps,
		"readMBps":        r.ReadMBps,
		"healthSummary":   r.HealthSummary,
		"health":          r.Health,
	}
}

func buildCheckupReport(when time.Time, drive, mode string, info DeviceInfo, speeds speedTestResult, verified int64, verdict checkupVerdict, reason string) checkupReport {
	return checkupReport{
		Date:            when.UTC().Format(time.RFC3339),
		DriveLetter:     checkupDriveLetter(drive),
		VolumeLabel:     info.VolumeName,
		Mode:            mode,
		Verdict:         string(verdict),
		Reason:          reason,
		Model:           info.DiskModel,
		SerialNumber:    info.DiskSerialNumber,
		AdvertisedBytes: info.TotalBytes,
		VerifiedBytes:   verified,
		WriteMBps:       speeds.WriteMBps,
		ReadMBps:        speeds.ReadMBps,
		HealthSummary:   checkupHealthSummary(info.Health),
		Health:          info.Health,
	}
}

// checkupDriveLetter returns only "<LETTER>:" so no folder, subst or UNC path
// ever enters a shareable report.
func checkupDriveLetter(drive string) string {
	s := strings.TrimSpace(drive)
	s = strings.TrimPrefix(s, `\\?\`)
	s = strings.TrimPrefix(s, `\\.\`)
	if len(s) >= 2 && s[1] == ':' && ((s[0] >= 'A' && s[0] <= 'Z') || (s[0] >= 'a' && s[0] <= 'z')) {
		return strings.ToUpper(s[:1]) + ":"
	}
	return ""
}

// checkupCardExt is the window's own format (FILEDO-1293): the members of
// data.checkup plus the two shareable renderings, so its Save report button
// writes exactly what `report <file.txt|file.html>` would have written.
const checkupCardExt = ".card"

func renderCheckupCard(r checkupReport, extraIdentity ...string) ([]byte, error) {
	html, err := renderCheckupHTML(r, extraIdentity...)
	if err != nil {
		return nil, err
	}
	card := sanitizeCheckupReport(r, extraIdentity...).toJSONMap()
	card["reportText"] = renderCheckupText(r, extraIdentity...)
	card["reportHtml"] = html
	// A proven defect outranks a later Stop, so the verdict alone does not say it.
	card["stopped"] = runStopRequested()
	return json.Marshal(card)
}

func checkupReportFormat(path string) (string, error) {
	if strings.TrimSpace(path) == "" {
		return "", exitClassf(10, "report requires a file path ending in .txt or .html - %s", checkupUsage)
	}
	switch strings.ToLower(filepath.Ext(path)) {
	case ".txt":
		return "txt", nil
	case ".html":
		return "html", nil
	case checkupCardExt:
		return "card", nil
	default:
		return "", exitClassf(10, "report file must end in .txt or .html - %s", checkupUsage)
	}
}

func validateCheckupReportPath(path string) error {
	if _, err := checkupReportFormat(path); err != nil {
		return err
	}
	dir := filepath.Dir(path)
	st, err := os.Stat(dir)
	if err != nil {
		return preRunError(fmt.Errorf("report folder %q does not exist or is not accessible: %w", dir, err))
	}
	if !st.IsDir() {
		return exitClassf(10, "report parent %q is not a folder", dir)
	}
	if _, err := os.Lstat(path); err == nil {
		return exitClassf(10, "report file %q already exists", path)
	} else if !os.IsNotExist(err) {
		return preRunError(fmt.Errorf("cannot check report file %q: %w", path, err))
	}
	return nil
}

func writeCheckupReport(path string, r checkupReport) error {
	format, err := checkupReportFormat(path)
	if err != nil {
		return err
	}
	var data []byte
	switch format {
	case "txt":
		data = []byte(renderCheckupText(r))
	case "html":
		rendered, rerr := renderCheckupHTML(r)
		if rerr != nil {
			return rerr
		}
		data = []byte(rendered)
	case "card":
		if data, err = renderCheckupCard(r); err != nil {
			return err
		}
	}
	dir := filepath.Dir(path)
	tmp, err := os.CreateTemp(dir, "."+filepath.Base(path)+".tmp-*")
	if err != nil {
		return fmt.Errorf("cannot create temporary report file in %q: %w", dir, err)
	}
	tmpName := tmp.Name()
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.Remove(tmpName)
		}
	}()
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("cannot write report file %q: %w", path, err)
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("cannot flush report file %q: %w", path, err)
	}
	if err := tmp.Close(); err != nil {
		return fmt.Errorf("cannot close report file %q: %w", path, err)
	}
	if err := renameNoReplace(tmpName, path); err != nil {
		return fmt.Errorf("cannot save report file %q: %w", path, err)
	}
	cleanup = false
	return nil
}

var (
	checkupWinUserPathRe   = newLazyRegexp(`(?i)[A-Za-z]:[\\/]Users[\\/][^\\/\s"'<>|]+(?:[\\/][^\\/\s"'<>|]*)*`)
	checkupUnixHomePathRe  = newLazyRegexp(`(?i)/(?:home|Users)/[^/\s"'<>|]+(?:/[^\s"'<>|]*)*`)
	checkupDomainAccountRe = newLazyRegexp(`(?i)\b[A-Za-z0-9._-]+\\[A-Za-z0-9._-]+\b`)
)

type checkupRedactor struct {
	paths []string
	names []string
}

func defaultCheckupRedactor(extra ...string) checkupRedactor {
	var paths []string
	var names []string
	addPath := func(p string) {
		p = strings.TrimSpace(p)
		if p == "" {
			return
		}
		p = strings.TrimRight(p, `\/`)
		if len(p) < 3 {
			return
		}
		paths = append(paths, p)
		alt := strings.ReplaceAll(p, `\`, `/`)
		if alt != p {
			paths = append(paths, alt)
		}
		altWin := strings.ReplaceAll(p, `/`, `\`)
		if altWin != p && altWin != alt {
			paths = append(paths, altWin)
		}
	}
	addName := func(n string) {
		n = strings.TrimSpace(n)
		if len(n) < 3 {
			return
		}
		names = append(names, n)
	}
	for _, k := range []string{"USERPROFILE", "HOME", "LOCALAPPDATA", "APPDATA"} {
		addPath(os.Getenv(k))
	}
	if hd, hp := os.Getenv("HOMEDRIVE"), os.Getenv("HOMEPATH"); hd != "" && hp != "" {
		addPath(hd + hp)
	}
	for _, k := range []string{"USERNAME", "USER", "COMPUTERNAME", "USERDOMAIN"} {
		addName(os.Getenv(k))
	}
	for _, x := range extra {
		x = strings.TrimSpace(x)
		if x == "" {
			continue
		}
		if strings.ContainsAny(x, `\/`) {
			addPath(x)
		} else {
			addName(x)
		}
	}
	sort.Slice(paths, func(i, j int) bool { return len(paths[i]) > len(paths[j]) })
	sort.Slice(names, func(i, j int) bool { return len(names[i]) > len(names[j]) })
	return checkupRedactor{paths: paths, names: names}
}

func (rd checkupRedactor) scrub(s string) string {
	s = cleanCheckupLine(s)
	for _, p := range rd.paths {
		re := regexp.MustCompile(`(?i)` + regexp.QuoteMeta(p) + `(?:[\\/][^\s"'<>|]*)*`)
		s = re.ReplaceAllString(s, "[redacted]")
	}
	s = checkupWinUserPathRe.ReplaceAllString(s, "[redacted]")
	s = checkupUnixHomePathRe.ReplaceAllString(s, "[redacted]")
	s = checkupDomainAccountRe.ReplaceAllString(s, "[redacted]")
	for _, n := range rd.names {
		re := regexp.MustCompile(`(?i)(?:^|[^A-Za-z0-9])(` + regexp.QuoteMeta(n) + `)(?:$|[^A-Za-z0-9])`)
		s = re.ReplaceAllStringFunc(s, func(m string) string {
			loc := re.FindStringSubmatchIndex(m)
			if len(loc) < 4 {
				return m
			}
			return m[:loc[2]] + "[redacted]" + m[loc[3]:]
		})
	}
	return strings.TrimSpace(s)
}

func cleanCheckupLine(s string) string {
	var b strings.Builder
	b.Grow(len(s))
	for _, r := range s {
		if r == '\r' || r == '\n' || r == '\t' || r < 0x20 || r == 0x7f {
			b.WriteByte(' ')
		} else {
			b.WriteRune(r)
		}
	}
	return strings.Join(strings.Fields(b.String()), " ")
}

func sanitizeCheckupReport(r checkupReport, extraIdentity ...string) checkupReport {
	rd := defaultCheckupRedactor(extraIdentity...)
	out := r
	out.Date = rd.scrub(r.Date)
	out.DriveLetter = checkupDriveLetter(r.DriveLetter)
	out.VolumeLabel = rd.scrub(r.VolumeLabel)
	out.Mode = rd.scrub(r.Mode)
	out.Verdict = rd.scrub(r.Verdict)
	out.Reason = rd.scrub(r.Reason)
	out.Model = rd.scrub(r.Model)
	out.SerialNumber = rd.scrub(r.SerialNumber)
	out.HealthSummary = rd.scrub(r.HealthSummary)
	return out
}

type checkupReportView struct {
	Date          string
	Target        string
	Depth         string
	Verdict       string
	Reason        string
	Model         string
	Serial        string
	Advertised    string
	Verified      string
	WriteSpeed    string
	ReadSpeed     string
	HealthSummary string
}

func buildCheckupReportView(r checkupReport, extraIdentity ...string) checkupReportView {
	s := sanitizeCheckupReport(r, extraIdentity...)
	date := s.Date
	if t, err := time.Parse(time.RFC3339, s.Date); err == nil {
		date = t.UTC().Format("2006-01-02 15:04:05 UTC")
	}
	if date == "" {
		date = "not reported"
	}
	target := s.DriveLetter
	if target == "" {
		target = "not reported"
	}
	if s.VolumeLabel != "" {
		target += " (" + s.VolumeLabel + ")"
	}
	depth := s.Mode
	if depth != "full" {
		depth = "quick"
	}
	return checkupReportView{
		Date:          date,
		Target:        target,
		Depth:         depth,
		Verdict:       orNotReported(s.Verdict),
		Reason:        orNotReported(s.Reason),
		Model:         orNotReported(s.Model),
		Serial:        orNotReported(s.SerialNumber),
		Advertised:    fmt.Sprintf("%.2f GB (%d bytes)", gbOf(int64(s.AdvertisedBytes)), s.AdvertisedBytes),
		Verified:      fmt.Sprintf("%.2f GB (%d bytes)", gbOf(s.VerifiedBytes), s.VerifiedBytes),
		WriteSpeed:    fmt.Sprintf("%.1f MB/s", s.WriteMBps),
		ReadSpeed:     fmt.Sprintf("%.1f MB/s", s.ReadMBps),
		HealthSummary: orNotReported(s.HealthSummary),
	}
}

func renderCheckupText(r checkupReport, extraIdentity ...string) string {
	v := buildCheckupReportView(r, extraIdentity...)
	var b strings.Builder
	b.WriteString("FileDO Drive Checkup Report\n")
	b.WriteString("===========================\n\n")
	fmt.Fprintf(&b, "Date:            %s\n", v.Date)
	fmt.Fprintf(&b, "Target:          %s\n", v.Target)
	fmt.Fprintf(&b, "Depth:           %s\n", v.Depth)
	fmt.Fprintf(&b, "Verdict:         %s\n", v.Verdict)
	fmt.Fprintf(&b, "Reason:          %s\n", v.Reason)
	fmt.Fprintf(&b, "Model:           %s\n", v.Model)
	fmt.Fprintf(&b, "Serial number:   %s\n", v.Serial)
	fmt.Fprintf(&b, "Advertised size: %s\n", v.Advertised)
	fmt.Fprintf(&b, "Verified size:   %s\n", v.Verified)
	fmt.Fprintf(&b, "Write speed:     %s\n", v.WriteSpeed)
	fmt.Fprintf(&b, "Read speed:      %s\n", v.ReadSpeed)
	fmt.Fprintf(&b, "Health summary:  %s\n", v.HealthSummary)
	return b.String()
}

const checkupHTMLHead = `<!DOCTYPE html>
<html lang="en">
<head>
<meta charset="utf-8">
<meta name="viewport" content="width=device-width, initial-scale=1">
<meta http-equiv="Content-Security-Policy" content="default-src 'none'; style-src 'unsafe-inline'">
<title>FileDO Drive Checkup Report</title>
<style>
  body { font-family: system-ui, -apple-system, "Segoe UI", sans-serif; color: #1b1f24; background: #fff; margin: 24px; line-height: 1.45; }
  main { max-width: 720px; margin: 0 auto; }
  h1 { font-size: 1.4rem; margin: 0 0 0.25rem 0; }
  .subtitle { color: #57606a; margin: 0 0 1rem 0; font-size: 0.95rem; }
  .verdict { border: 1px solid #d0d7de; border-left: 4px solid #1b1f24; padding: 12px 16px; margin: 0 0 1.25rem 0; background: #f6f8fa; }
  .verdict strong { font-size: 1.1rem; display: block; }
  .verdict span { display: block; margin-top: 4px; color: #32383f; }
  table { width: 100%; border-collapse: collapse; margin: 0 0 1.25rem 0; }
  th, td { text-align: left; padding: 8px 10px; border-bottom: 1px solid #d8dee4; vertical-align: top; }
  th { width: 34%; color: #57606a; font-weight: 600; }
  td { overflow-wrap: anywhere; }
  footer { color: #57606a; font-size: 0.85rem; }
  @media print {
    body { margin: 0; }
    main { max-width: none; }
    .verdict { background: #fff; }
  }
</style>
</head>
<body>
<main>
  <h1>FileDO Drive Checkup Report</h1>
  <p class="subtitle">Target: `

const checkupHTMLFoot = `    </tbody>
  </table>
  <footer>Generated by FileDO. Personal paths, user names and computer names are omitted.</footer>
</main>
</body>
</html>
`

// writeCheckupHTMLEscaped writes s as HTML text, matching html/template's
// htmlReplacementTable without importing html/template (which disables Go
// linker dead-method elimination via reflect.Value.MethodByName).
func writeCheckupHTMLEscaped(b *strings.Builder, s string) {
	last := 0
	for i := 0; i < len(s); i++ {
		var esc string
		switch s[i] {
		case 0:
			esc = "\uFFFD"
		case '&':
			esc = "&amp;"
		case '<':
			esc = "&lt;"
		case '>':
			esc = "&gt;"
		case '"':
			esc = "&#34;"
		case '\'':
			esc = "&#39;"
		case '+':
			esc = "&#43;"
		default:
			continue
		}
		b.WriteString(s[last:i])
		b.WriteString(esc)
		last = i + 1
	}
	b.WriteString(s[last:])
}

func renderCheckupHTML(r checkupReport, extraIdentity ...string) (string, error) {
	v := buildCheckupReportView(r, extraIdentity...)
	var b strings.Builder
	b.Grow(len(checkupHTMLHead) + len(checkupHTMLFoot) + 1024)
	b.WriteString(checkupHTMLHead)
	writeCheckupHTMLEscaped(&b, v.Target)
	b.WriteString(" &middot; ")
	writeCheckupHTMLEscaped(&b, v.Date)
	b.WriteString("</p>\n  <section class=\"verdict\">\n    <strong>")
	writeCheckupHTMLEscaped(&b, v.Verdict)
	b.WriteString("</strong>\n    <span>")
	writeCheckupHTMLEscaped(&b, v.Reason)
	b.WriteString("</span>\n  </section>\n  <table>\n    <tbody>\n")

	rows := [12][2]string{
		{"Date", v.Date},
		{"Target", v.Target},
		{"Depth", v.Depth},
		{"Verdict", v.Verdict},
		{"Reason", v.Reason},
		{"Model", v.Model},
		{"Serial number", v.Serial},
		{"Advertised size", v.Advertised},
		{"Verified size", v.Verified},
		{"Write speed", v.WriteSpeed},
		{"Read speed", v.ReadSpeed},
		{"Health summary", v.HealthSummary},
	}
	for _, row := range rows {
		b.WriteString("      <tr><th>")
		b.WriteString(row[0])
		b.WriteString("</th><td>")
		writeCheckupHTMLEscaped(&b, row[1])
		b.WriteString("</td></tr>\n")
	}

	b.WriteString(checkupHTMLFoot)
	return b.String(), nil
}
