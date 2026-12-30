package servwire

import (
	"testing"

	"filedo/privops"
)

func TestPrivOpsCarryOnlyTheirOwnMember(t *testing.T) {
	service := &privops.ServiceRequest{Action: "start", Name: "x"}
	for _, op := range []string{OpPrivStatus, OpPrivService, OpPrivEnv, OpPrivFirewall, OpPrivHosts,
		OpPrivInstaller, OpPrivElevatedRun, OpPrivRollback} {
		if !IsAdminOp(op) || !IsPrivOp(op) || IsBaseOp(op) {
			t.Errorf("%s: wrong class", op)
		}
		if got := (&Request{Protocol: Protocol, Op: op, PrivService: service}).valid(); got != (op == OpPrivService) {
			t.Errorf("%s with a service member: %v", op, got)
		}
	}
	if !(&Request{Op: OpPrivStatus}).valid() || (&Request{Op: OpPrivService}).valid() {
		t.Error("status needs no member, service needs its own")
	}
	for _, bad := range []*Request{
		{Op: OpPrivService, PrivService: service, Path: `C:\x`},
		{Op: OpPrivService, PrivService: service, Guest: "g"},
		{Op: OpPrivService, PrivService: service, PrivEnv: &privops.EnvRequest{}},
		{Op: OpStatus, PrivService: service},
		{Op: OpHealth, Drive: "C:", PrivEnv: &privops.EnvRequest{}},
	} {
		if bad.valid() {
			t.Errorf("accepted %+v", bad)
		}
	}
}
