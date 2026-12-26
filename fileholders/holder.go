// The type travels over the service's channel, so it has no build constraint.

package fileholders

// Holder is one program Windows reports as holding a file.
type Holder struct {
	PID     uint32  `json:"pid"`
	Name    string  `json:"name"`
	Service string  `json:"service,omitempty"`
	Path    string  `json:"path,omitempty"`    // "" when Windows does not tell it
	Session *uint32 `json:"session,omitempty"` // desktop session; nil when not told
}
