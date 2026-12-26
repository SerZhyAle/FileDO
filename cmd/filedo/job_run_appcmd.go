package main

import (
	"fmt"
	"strings"
)

// `job run` (FILEDO-0416; APP-COMMANDS 0.10 item AG.1): hand one ordinary verb
// of filedo.exe to the job host of the window program - now, on the line of the
// disk it writes to, or in a named queue - and answer at once with the run id
// and the events file the host chose. filedo.exe checks the words it can check
// itself (the options, the queue name, a verb that cannot be a job) and the
// window program does the rest; with no window program running, the verb's cold
// start starts it in the tray (`--startup --tray`) and asks again.

// jobQueueNamePattern is a queue name: a letter or digit first, then letters,
// digits, spaces, `-` and `_`, at most 32 characters ("NAS", "USB 2").
var jobQueueNamePattern = newLazyRegexp(`^[\p{L}\p{N}][\p{L}\p{N} _-]{0,31}$`)

// jobRunNotQueueable are first words that never become a job: the job verbs and
// every other app command (item AH.3), and the verbs that open a window or stop local processes.
var jobRunNotQueueable = map[string]bool{"ui": true, "dm": true, "run": true, "process": true}

// splitJobRunArgs splits `job run` arguments at the first `--` into the
// options of job run and the handed command line.
func splitJobRunArgs(args []string) (opts []string, handed []string, sawDash bool) {
	for i, a := range args {
		if a == "--" {
			return args[:i], args[i+1:], true
		}
	}
	return args, nil, false
}

// jobRunProblem checks a `job run` request before it is forwarded: the reason
// token and the sentence of a refusal, or "" when the request may go on.
func jobRunProblem(e *appCmdEntry, args []string) (reason, message string) {
	optArgs, handed, sawDash := splitJobRunArgs(args)
	opts, problem := parseAppCmdArgs(e, optArgs)
	if problem != "" {
		return reasonBadArgument, problem
	}
	if !sawDash || len(handed) == 0 || strings.TrimSpace(handed[0]) == "" {
		return reasonBadArgument, "job run needs -- and then the FileDO command to run, as in: filedo job run --place line -- copy C:\\from D:\\to"
	}
	place := opts["place"]
	if place == "" {
		place = "now"
	}
	queue, hasQueue := opts["queue"]
	switch {
	case place == "queue" && (!hasQueue || queue == ""):
		return reasonBadArgument, "--place queue needs --queue <name>"
	case place != "queue" && hasQueue:
		return reasonBadArgument, "--queue goes with --place queue"
	case hasQueue && !jobQueueNamePattern.MatchString(queue):
		return reasonBadArgument, "a queue name has 1 to 32 letters, digits, spaces, - or _, and starts with a letter or digit"
	}
	first := strings.ToLower(strings.TrimSpace(handed[0]))
	if appCmdFirstWords[first] || jobRunNotQueueable[first] {
		return "not-queueable", fmt.Sprintf("%s cannot be run as a job; run it directly.", handed[0])
	}
	return "", ""
}
