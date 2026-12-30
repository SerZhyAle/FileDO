package servwire

import (
	"reflect"

	"filedo/privops"
)

// The privileged operations (FILEDO-2020). They are additive: Protocol stays
// the same, and a service that does not know one refuses it as a bad request.
// The service checks the owner's switch of the calling account itself and
// writes its audit line before it acts.
const (
	OpPrivStatus      = "priv-status"
	OpPrivService     = "priv-service"
	OpPrivEnv         = "priv-env"
	OpPrivFirewall    = "priv-firewall"
	OpPrivHosts       = "priv-hosts"
	OpPrivInstaller   = "priv-installer"
	OpPrivElevatedRun = "priv-elevated-run"
	OpPrivRollback    = "priv-rollback"
)

// The refusals only the privileged operations use.
const (
	RefusalUnlisted         = privops.RefusalUnlisted
	RefusalChecksumMismatch = privops.RefusalChecksumMismatch
	RefusalNotOwned         = privops.RefusalNotOwned
	RefusalAuditFailed      = privops.RefusalAuditFailed
)

// IsPrivOp reports whether op is one of the privileged operations.
func IsPrivOp(op string) bool {
	switch op {
	case OpPrivStatus, OpPrivService, OpPrivEnv, OpPrivFirewall, OpPrivHosts,
		OpPrivInstaller, OpPrivElevatedRun, OpPrivRollback:
		return true
	}
	return false
}

// hasPrivMember reports whether any privileged request member is set.
func (r *Request) hasPrivMember() bool {
	return r.PrivService != nil || r.PrivEnv != nil || r.PrivFirewall != nil || r.PrivHosts != nil ||
		r.PrivInstaller != nil || r.PrivElevatedRun != nil || r.PrivRollback != nil
}

// validPriv reports whether a privileged request carries its own member and
// nothing else. The values are judged by privops, whose refusals say why.
func (r *Request) validPriv() bool {
	rest := *r
	rest.Protocol, rest.Op = 0, ""
	have := true
	switch r.Op {
	case OpPrivStatus:
	case OpPrivService:
		have, rest.PrivService = r.PrivService != nil, nil
	case OpPrivEnv:
		have, rest.PrivEnv = r.PrivEnv != nil, nil
	case OpPrivFirewall:
		have, rest.PrivFirewall = r.PrivFirewall != nil, nil
	case OpPrivHosts:
		have, rest.PrivHosts = r.PrivHosts != nil, nil
	case OpPrivInstaller:
		have, rest.PrivInstaller = r.PrivInstaller != nil, nil
	case OpPrivElevatedRun:
		have, rest.PrivElevatedRun = r.PrivElevatedRun != nil, nil
	case OpPrivRollback:
		have, rest.PrivRollback = r.PrivRollback != nil, nil
	default:
		return false
	}
	return have && reflect.ValueOf(rest).IsZero()
}
