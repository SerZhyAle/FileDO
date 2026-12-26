//go:build windows

package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"syscall"
	"time"

	"filedo/diskvolume"
	"filedo/servwire"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/svc"
	"golang.org/x/sys/windows/svc/mgr"
)

const (
	journalSize = 128 << 20
	serviceWait = 60 * time.Second
)

// waitState polls until the service is in the wanted state.
func waitState(s *mgr.Service, want svc.State) error {
	for end := time.Now().Add(serviceWait); ; time.Sleep(200 * time.Millisecond) {
		st, err := s.Query()
		if err != nil {
			return fmt.Errorf("query the service: %w", err)
		}
		if st.State == want {
			return nil
		}
		if want == svc.Running && st.State == svc.Stopped {
			return errors.New("the service stopped right after its start; see its log")
		}
		if time.Now().After(end) {
			return errors.New("the service did not change its state in time")
		}
	}
}

func stopService(s *mgr.Service) error {
	_, err := s.Control(svc.Stop)
	if err != nil && !errors.Is(err, windows.ERROR_SERVICE_NOT_ACTIVE) && !errors.Is(err, windows.ERROR_SERVICE_CANNOT_ACCEPT_CTRL) {
		return fmt.Errorf("stop the service: %w", err)
	}
	return waitState(s, svc.Stopped)
}

// openService returns nil when the service is not registered.
func openService(m *mgr.Mgr) (*mgr.Service, error) {
	s, err := m.OpenService(servwire.ServiceName)
	if errors.Is(err, windows.ERROR_SERVICE_DOES_NOT_EXIST) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("open the service: %w", err)
	}
	return s, nil
}

// savedConfig is the config of the install being updated, nil when there is
// none. One that cannot be read is refused unless the command line says every
// setting: the defaults would switch recording on unasked.
func savedConfig(dir string, c command) (*config, error) {
	saved, err := readConfig(dir)
	switch {
	case err == nil:
		return &saved, nil
	case errors.Is(err, fs.ErrNotExist):
		return nil, nil
	case c.account != "" && (c.history || c.noHistory) && (c.adminQueries || c.noAdmin):
		return nil, nil
	}
	return nil, fmt.Errorf("the saved settings cannot be read: %w; to replace them say all of them: --account, --history or --no-history, --admin-queries or --no-admin-queries", err)
}

// installConfig is the config an install writes, without the account: what is
// saved, changed only where the command line says so. saved is nil on a first
// install, where everything is on.
func installConfig(saved *config, c command) config {
	var next config
	if saved != nil {
		next = *saved
	}
	if c.history || c.noHistory {
		next.NoHistory = c.noHistory
	}
	if c.adminQueries || c.noAdmin {
		next.NoAdminQueries = c.noAdmin
	}
	return next
}

func install(c command, out io.Writer) error {
	dirs, err := fixedFolders()
	if err != nil {
		return err
	}
	if _, err := present(dirs.program); err != nil {
		return err
	}
	there, err := present(dirs.data)
	if err != nil {
		return err
	}
	// Read before the service is stopped, and only from a folder that passed
	// the administrator check: it names the account that may ask.
	var saved *config
	if there {
		if err := makeDataFolder(dirs.data); err != nil {
			return err
		}
		if saved, err = savedConfig(dirs.data, c); err != nil {
			return err
		}
	}
	next := installConfig(saved, c)
	sid, err := installAccount(c.account, saved)
	if err != nil {
		return err
	}
	next.Account = sid.String()
	source, err := os.Executable()
	if err != nil {
		return err
	}
	m, err := mgr.Connect()
	if err != nil {
		return fmt.Errorf("service manager: %w", err)
	}
	defer m.Disconnect()
	s, err := openService(m)
	if err != nil {
		return err
	}
	defer func() {
		if s != nil {
			s.Close()
		}
	}()
	if s != nil {
		if err := stopService(s); err != nil {
			return err
		}
	}

	if err := os.Mkdir(dirs.program, 0o755); err != nil && !errors.Is(err, os.ErrExist) {
		return err
	}
	if _, err := present(dirs.program); err != nil {
		return err
	}
	target := filepath.Join(dirs.program, exeName)
	same, err := sameFile(source, target)
	if err != nil {
		return err
	}
	if !same {
		data, err := os.ReadFile(source)
		if err != nil {
			return err
		}
		if err := replaceFile(target, data); err != nil {
			return fmt.Errorf("copy the program to %s: %w", target, err)
		}
	}
	fmt.Fprintf(out, "Program: %s (%s)\n", target, version)
	if err := makeDataFolder(dirs.data); err != nil {
		return err
	}
	if err := writeConfig(dirs.data, next); err != nil {
		return err
	}
	historyMode, adminMode := onOff(!next.NoHistory), onOff(!next.NoAdminQueries)
	if next.NoHistory {
		historyMode += " (install --history switches it on)"
	}
	if next.NoAdminQueries {
		adminMode += " (install --admin-queries switches them on)"
	}
	fmt.Fprintf(out, "Data: %s\nAllowed account: %s\nHistory: %s\n", dirs.data, accountName(sid), historyMode)
	fmt.Fprintf(out, "Administrator queries: %s\n", adminMode)

	volumes, err := diskvolume.Volumes()
	if err != nil {
		return err
	}
	for _, v := range volumes {
		changed, err := diskvolume.RaiseJournal(v.Root, journalSize)
		switch {
		case err != nil:
			fmt.Fprintf(out, "Change journal of %s not raised: %v\n", v.Root, err)
		case changed:
			fmt.Fprintf(out, "Change journal of %s raised to %d MB\n", v.Root, journalSize>>20)
		}
	}

	conf := mgr.Config{
		DisplayName:      folderName,
		Description:      "Keeps an index of the local disks for FileDO.",
		StartType:        mgr.StartAutomatic,
		ServiceStartName: "LocalSystem",
	}
	if s == nil {
		if s, err = m.CreateService(servwire.ServiceName, target, conf); err != nil {
			return fmt.Errorf("register the service: %w", err)
		}
	} else {
		have, err := s.Config()
		if err != nil {
			return fmt.Errorf("read the service: %w", err)
		}
		have.DisplayName, have.Description = conf.DisplayName, conf.Description
		have.StartType, have.ServiceStartName = conf.StartType, conf.ServiceStartName
		have.BinaryPathName = syscall.EscapeArg(target)
		if err := s.UpdateConfig(have); err != nil {
			return fmt.Errorf("update the service: %w", err)
		}
	}
	restart := []mgr.RecoveryAction{
		{Type: mgr.ServiceRestart, Delay: 5 * time.Second},
		{Type: mgr.ServiceRestart, Delay: 30 * time.Second},
		{Type: mgr.ServiceRestart, Delay: time.Minute},
	}
	if err := s.SetRecoveryActions(restart, 24*60*60); err != nil {
		return fmt.Errorf("set the restart after a failure: %w", err)
	}
	if err := s.Start(); err != nil {
		return fmt.Errorf("start the service: %w", err)
	}
	// The service reports Running only once its pipe listens.
	if err := waitState(s, svc.Running); err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), serviceWait)
	defer cancel()
	// An account that is not the allowed one is refused by the pipe itself.
	_, err = servwire.NewClient().Call(ctx, servwire.Request{Op: servwire.OpStatus})
	if err != nil && !errors.Is(err, windows.ERROR_ACCESS_DENIED) {
		return fmt.Errorf("the service does not answer: %w", err)
	}
	fmt.Fprintln(out, "The service is running.")
	return nil
}

func accountName(sid *windows.SID) string {
	name, domain, _, err := sid.LookupAccount("")
	if err != nil {
		return sid.String()
	}
	return domain + `\` + name
}

func uninstall(out io.Writer) error {
	dirs, err := fixedFolders()
	if err != nil {
		return err
	}
	// Both are checked before anything is touched.
	haveProgram, err := present(dirs.program)
	if err != nil {
		return err
	}
	haveData, err := present(dirs.data)
	if err != nil {
		return err
	}
	m, err := mgr.Connect()
	if err != nil {
		return fmt.Errorf("service manager: %w", err)
	}
	defer m.Disconnect()
	s, err := openService(m)
	if err != nil {
		return err
	}
	if s == nil && !haveProgram && !haveData {
		fmt.Fprintln(out, "There is nothing to remove.")
		return nil
	}
	if s != nil {
		defer s.Close()
		if err := stopService(s); err != nil {
			return err
		}
		if err := s.Delete(); err != nil && !errors.Is(err, windows.ERROR_SERVICE_MARKED_FOR_DELETE) {
			return fmt.Errorf("remove the service: %w", err)
		}
		fmt.Fprintln(out, "Service removed.")
	}
	if haveData {
		// A link inside is removed itself, never followed.
		if err := os.RemoveAll(dirs.data); err != nil {
			return err
		}
		fmt.Fprintf(out, "Removed: %s\n", dirs.data)
	}
	if haveProgram {
		if err := moveSelfOut(dirs.program); err != nil {
			return err
		}
		if err := os.RemoveAll(dirs.program); err != nil {
			return err
		}
		fmt.Fprintf(out, "Removed: %s\n", dirs.program)
	}
	fmt.Fprintln(out, "The change journals of the disks stay as they are.")
	return nil
}

// moveSelfOut lets the installed copy remove its own folder: a running program
// cannot be deleted, but it can be moved, and Windows removes it at the next
// start.
func moveSelfOut(program string) error {
	self, err := os.Executable()
	if err != nil {
		return err
	}
	same, err := sameFile(self, filepath.Join(program, exeName))
	if err != nil || !same {
		return err
	}
	windir, err := windows.GetSystemWindowsDirectory()
	if err != nil {
		return err
	}
	to := filepath.Join(windir, "Temp", fmt.Sprintf("filedoserv-removed-%d.exe", time.Now().UnixNano()))
	if err := os.Rename(self, to); err != nil {
		return fmt.Errorf("move the running program out: %w", err)
	}
	p, err := windows.UTF16PtrFromString(to)
	if err != nil {
		return err
	}
	return windows.MoveFileEx(p, nil, windows.MOVEFILE_DELAY_UNTIL_REBOOT)
}
