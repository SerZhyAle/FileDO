//go:build windows

// Command filedoserv is the resident service that keeps an index of the local
// disks and answers "filedo sizes" and "filedo list" from it. It is installed
// and removed by an explicit command and is not part of any package of FileDO.
package main

import (
	"errors"
	"fmt"
	"io"
	"os"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/svc"
)

var version = "dev"

// The exit codes used here, of the vocabulary of cmd/filedo/outcome.go.
const (
	exitDone       = 0
	exitFailed     = 1
	exitUsage      = 10
	exitNotReady   = 11
	exitPermission = 12
)

const usage = `filedoserv - the FileDO index service

  filedoserv install [--account <name>] [--history | --no-history]
                     [--admin-queries | --no-admin-queries]
                                                         install or update the service (administrator);
                                                         an update keeps what it is not told to change
  filedoserv uninstall                                   remove the service, its program and data (administrator)
  filedoserv erase-history                               erase the kept history (administrator)
  filedoserv status [--json]                             what the service holds
  filedoserv questions [--json]                          the noted administrator queries (administrator)
  filedoserv audit [--json]                              the noted privileged operations (administrator)
  filedoserv version                                     the version of this program
`

// command is one parsed command line.
type command struct {
	word    string
	account string
	// The words of install. A pair with neither said keeps what is saved.
	history      bool
	noHistory    bool
	adminQueries bool
	noAdmin      bool
	json         bool
}

var errUsage = errors.New("usage")

func parse(args []string) (command, error) {
	var c command
	if len(args) == 0 {
		return c, errUsage
	}
	c.word = args[0]
	rest := args[1:]
	switch c.word {
	case "install":
		for i := 0; i < len(rest); i++ {
			switch rest[i] {
			case "--account":
				if c.account != "" || i+1 >= len(rest) || rest[i+1] == "" {
					return c, errUsage
				}
				i++
				c.account = rest[i]
			case "--history":
				if c.history || c.noHistory {
					return c, errUsage
				}
				c.history = true
			case "--no-history":
				if c.history || c.noHistory {
					return c, errUsage
				}
				c.noHistory = true
			case "--admin-queries":
				if c.adminQueries || c.noAdmin {
					return c, errUsage
				}
				c.adminQueries = true
			case "--no-admin-queries":
				if c.adminQueries || c.noAdmin {
					return c, errUsage
				}
				c.noAdmin = true
			default:
				return c, errUsage
			}
		}
	case "status", "questions", "audit":
		if len(rest) == 1 && rest[0] == "--json" {
			c.json = true
		} else if len(rest) != 0 {
			return c, errUsage
		}
	case "uninstall", "erase-history", "version":
		if len(rest) != 0 {
			return c, errUsage
		}
	default:
		return c, errUsage
	}
	return c, nil
}

// failure is an error with its exit code.
type failure struct {
	code int
	err  error
}

func (f failure) Error() string { return f.err.Error() }
func (f failure) Unwrap() error { return f.err }

func failf(code int, format string, args ...any) error {
	return failure{code, fmt.Errorf(format, args...)}
}

func exitCode(err error) int {
	var f failure
	switch {
	case err == nil:
		return exitDone
	case errors.As(err, &f):
		return f.code
	case errors.Is(err, windows.ERROR_ACCESS_DENIED):
		return exitPermission
	}
	return exitFailed
}

func run(args []string, out, errOut io.Writer, elevated bool) int {
	c, err := parse(args)
	if err != nil {
		fmt.Fprint(errOut, usage)
		return exitUsage
	}
	if !elevated && (c.word == "install" || c.word == "uninstall" || c.word == "erase-history" || c.word == "questions" || c.word == "audit") {
		fmt.Fprintf(errOut, "filedoserv: %s needs administrator rights\n", c.word)
		return exitPermission
	}
	switch c.word {
	case "version":
		fmt.Fprintln(out, version)
	case "install":
		err = install(c, out)
	case "uninstall":
		err = uninstall(out)
	case "erase-history":
		err = eraseHistory(out)
	case "status":
		err = status(c.json, out)
	case "questions":
		err = questions(c.json, out)
	case "audit":
		err = auditTrail(c.json, out)
	}
	if err != nil {
		fmt.Fprintf(errOut, "filedoserv: %v\n", err)
	}
	return exitCode(err)
}

func main() {
	// The service manager starts the program without a word.
	if len(os.Args) == 1 {
		if is, err := svc.IsWindowsService(); err == nil && is {
			os.Exit(serveService())
		}
	}
	os.Exit(run(os.Args[1:], os.Stdout, os.Stderr, windows.GetCurrentProcessToken().IsElevated()))
}
