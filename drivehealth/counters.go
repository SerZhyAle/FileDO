// Package drivehealth reads the health counters of physical disks as Windows
// reports them. "filedo" asks with the caller's rights; the filedoserv service
// asks with its own for what Windows refused to "filedo".
package drivehealth

import (
	"fmt"
	"strconv"
	"strings"
)

// Status classifies the outcome of reading Windows physical drive
// health telemetry. Health telemetry is strictly informational and never alters
// a speed, read-sweep, or fake-capacity verdict.
type Status string

const (
	StatusOK            Status = "ok"
	StatusNotReported   Status = "not_reported"
	StatusRequiresAdmin Status = "requires_admin"
	StatusUnavailable   Status = "unavailable"
	StatusTimeout       Status = "timeout"
)

const (
	MsgNotReported   = "Not reported by this drive or adapter"
	MsgRequiresAdmin = "Unavailable without administrator rights"
	MsgUnavailable   = "Unavailable (requires administrator rights or drive not accessible)"
	Note             = "Hardware telemetry reported by Windows; separate from FileDO read and capacity test verdicts."
)

// Counters holds read-only physical drive reliability counters as
// reported by Windows. Every numeric counter is a pointer so an unreported
// field stays nil and is never rendered as a misleading zero.
type Counters struct {
	Status                 Status  `json:"status"`
	Source                 string  `json:"source,omitempty"`
	PhysicalDriveNumber    *int    `json:"physicalDriveNumber,omitempty"`
	TemperatureC           *int    `json:"temperatureC,omitempty"`
	WearPercent            *int    `json:"wearPercent,omitempty"`
	ReadErrorsTotal        *uint64 `json:"readErrorsTotal,omitempty"`
	ReadErrorsUncorrected  *uint64 `json:"readErrorsUncorrected,omitempty"`
	WriteErrorsTotal       *uint64 `json:"writeErrorsTotal,omitempty"`
	WriteErrorsUncorrected *uint64 `json:"writeErrorsUncorrected,omitempty"`
	MediaErrors            *uint64 `json:"mediaErrors,omitempty"`
	PowerOnHours           *uint64 `json:"powerOnHours,omitempty"`
	Message                string  `json:"message,omitempty"`
	Note                   string  `json:"note"`
	// Refused says that Windows refused the counters query to this process.
	Refused bool `json:"-"`
}

// HasAnyCounter reports whether at least one hardware counter was returned.
func (h *Counters) HasAnyCounter() bool {
	if h == nil {
		return false
	}
	return h.TemperatureC != nil ||
		h.WearPercent != nil ||
		h.ReadErrorsTotal != nil ||
		h.WriteErrorsTotal != nil ||
		h.MediaErrors != nil ||
		h.PowerOnHours != nil
}

// DisplayMessage returns the plain-language status text for non-ok outcomes.
func (h *Counters) DisplayMessage() string {
	if h == nil {
		return MsgUnavailable
	}
	if h.Message != "" {
		return h.Message
	}
	switch h.Status {
	case StatusNotReported:
		return MsgNotReported
	case StatusRequiresAdmin:
		return MsgRequiresAdmin
	case StatusUnavailable, StatusTimeout:
		return MsgUnavailable
	default:
		return ""
	}
}

// FormatHealthBlock formats the compact "Health Counters (as reported by Windows)"
// section for CLI text Drive Info output.
func (h *Counters) FormatHealthBlock() string {
	if h == nil {
		return ""
	}
	var b strings.Builder
	b.WriteString("  --- Health Counters (as reported by Windows) ---\n")
	if h.Status == StatusOK && h.HasAnyCounter() {
		if h.TemperatureC != nil {
			b.WriteString(fmt.Sprintf("  Temperature:   %d C\n", *h.TemperatureC))
		} else {
			b.WriteString("  Temperature:   Unavailable\n")
		}
		if h.WearPercent != nil {
			b.WriteString(fmt.Sprintf("  Wear:          %d%%\n", *h.WearPercent))
		} else {
			b.WriteString("  Wear:          Unavailable\n")
		}
		b.WriteString(fmt.Sprintf("  Read Errors:   %s\n", formatErrorCounter(h.ReadErrorsTotal, h.ReadErrorsUncorrected)))
		b.WriteString(fmt.Sprintf("  Write Errors:  %s\n", formatErrorCounter(h.WriteErrorsTotal, h.WriteErrorsUncorrected)))
		if h.MediaErrors != nil {
			b.WriteString(fmt.Sprintf("  Media Errors:  %s\n", formatUint64Count(*h.MediaErrors)))
		}
		if h.PowerOnHours != nil {
			b.WriteString(fmt.Sprintf("  Power-On:      %s hours\n", formatUint64Count(*h.PowerOnHours)))
		} else {
			b.WriteString("  Power-On:      Unavailable\n")
		}
	} else {
		b.WriteString(fmt.Sprintf("  Status:        %s\n", h.DisplayMessage()))
	}
	note := h.Note
	if note == "" {
		note = Note
	}
	b.WriteString(fmt.Sprintf("  Note:          %s\n", note))
	b.WriteString("  ------------------------------------------------\n")
	return b.String()
}

func formatErrorCounter(total, uncorrected *uint64) string {
	if total == nil {
		return "Unavailable"
	}
	if uncorrected != nil && *uncorrected > 0 {
		return fmt.Sprintf("%s (%s uncorrected)", formatUint64Count(*total), formatUint64Count(*uncorrected))
	}
	return formatUint64Count(*total)
}

func formatUint64Count(n uint64) string {
	s := strconv.FormatUint(n, 10)
	if len(s) <= 3 {
		return s
	}
	var b strings.Builder
	lead := len(s) % 3
	if lead > 0 {
		b.WriteString(s[:lead])
	}
	for i := lead; i < len(s); i += 3 {
		if b.Len() > 0 {
			b.WriteByte(' ')
		}
		b.WriteString(s[i : i+3])
	}
	return b.String()
}

// Merge fills the counters dst has not from src.
func Merge(dst, src *Counters) {
	if dst == nil || src == nil {
		return
	}
	if dst.TemperatureC == nil && src.TemperatureC != nil {
		v := *src.TemperatureC
		dst.TemperatureC = &v
	}
	if dst.WearPercent == nil && src.WearPercent != nil {
		v := *src.WearPercent
		dst.WearPercent = &v
	}
	if dst.ReadErrorsTotal == nil && src.ReadErrorsTotal != nil {
		v := *src.ReadErrorsTotal
		dst.ReadErrorsTotal = &v
	}
	if dst.ReadErrorsUncorrected == nil && src.ReadErrorsUncorrected != nil {
		v := *src.ReadErrorsUncorrected
		dst.ReadErrorsUncorrected = &v
	}
	if dst.WriteErrorsTotal == nil && src.WriteErrorsTotal != nil {
		v := *src.WriteErrorsTotal
		dst.WriteErrorsTotal = &v
	}
	if dst.WriteErrorsUncorrected == nil && src.WriteErrorsUncorrected != nil {
		v := *src.WriteErrorsUncorrected
		dst.WriteErrorsUncorrected = &v
	}
	if dst.MediaErrors == nil && src.MediaErrors != nil {
		v := *src.MediaErrors
		dst.MediaErrors = &v
	}
	if dst.PowerOnHours == nil && src.PowerOnHours != nil {
		v := *src.PowerOnHours
		dst.PowerOnHours = &v
	}
}
