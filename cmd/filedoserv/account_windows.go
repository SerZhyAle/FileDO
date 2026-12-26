//go:build windows

package main

import (
	"fmt"

	"golang.org/x/sys/windows"
)

// allowedAccount is the SID of the one account that may ask the service: the
// named one, or the account that runs this program.
func allowedAccount(name string) (*windows.SID, error) {
	var sid *windows.SID
	if name == "" {
		user, err := windows.GetCurrentProcessToken().GetTokenUser()
		if err != nil {
			return nil, fmt.Errorf("the current account: %w", err)
		}
		sid = user.User.Sid
	} else {
		s, _, _, err := windows.LookupSID("", name)
		if err != nil {
			return nil, failf(exitUsage, "account %q is not found: %w", name, err)
		}
		sid = s
	}
	_, _, use, err := sid.LookupAccount("")
	if err != nil {
		return nil, fmt.Errorf("account %s: %w", sid, err)
	}
	if err := accountRule(sid, use); err != nil {
		return nil, err
	}
	return sid, nil
}

// installAccount is the account the written config allows: the named one, else
// the one the updated install allows already, else the caller's. A kept one is
// not looked up again: an update must not fail where the lookup cannot run.
func installAccount(name string, saved *config) (*windows.SID, error) {
	if name != "" || saved == nil || saved.Account == "" {
		return allowedAccount(name)
	}
	sid, err := windows.StringToSid(saved.Account)
	if err != nil {
		return nil, failf(exitUsage, "the saved account %q is not usable, name one with --account: %w", saved.Account, err)
	}
	return sid, nil
}

// accountRule admits one person's account: not SYSTEM, a service account or a
// group.
func accountRule(sid *windows.SID, use uint32) error {
	for _, k := range []windows.WELL_KNOWN_SID_TYPE{windows.WinLocalSystemSid, windows.WinLocalServiceSid, windows.WinNetworkServiceSid} {
		if sid.IsWellKnown(k) {
			return failf(exitUsage, "%s is a system account: name a person's account", sid)
		}
	}
	if use != windows.SidTypeUser {
		return failf(exitUsage, "%s is not one user's account (a group?): name a person's account", sid)
	}
	return nil
}
