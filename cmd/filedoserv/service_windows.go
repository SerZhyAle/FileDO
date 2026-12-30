//go:build windows

package main

import (
	"context"
	"fmt"
	"path/filepath"
	"time"

	"filedo/diskvolume"
	"filedo/servwire"

	"golang.org/x/sys/windows/svc"
)

type service struct{}

// serveService runs under the service manager.
func serveService() int {
	if err := svc.Run(servwire.ServiceName, service{}); err != nil {
		return exitFailed
	}
	return exitDone
}

// Execute reports Running once the pipe listens, and stops after every follower
// has saved its index.
func (service) Execute(_ []string, requests <-chan svc.ChangeRequest, states chan<- svc.Status) (bool, uint32) {
	states <- svc.Status{State: svc.StartPending}
	dirs, err := fixedFolders()
	if err != nil {
		return false, 1
	}
	// The service writes only into its data folder, and only when install made it.
	if there, err := present(dirs.data); err != nil || !there {
		return false, 1
	}
	log := &logger{path: filepath.Join(dirs.data, logName), limit: logLimit}
	fail := func(err error) (bool, uint32) {
		log.Printf("start: %v", err)
		return false, 1
	}
	conf, err := readConfig(dirs.data)
	if err != nil {
		return fail(err)
	}
	if err := diskvolume.EnableBackupPrivilege(); err != nil {
		return fail(err)
	}
	listener, err := servwire.Listen(servwire.PipeName, conf.Account)
	if err != nil {
		return fail(fmt.Errorf("listen: %w", err))
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	set := &volumeSet{
		data:     dirs.data,
		logf:     log.Printf,
		byRoot:   map[byte]*followed{},
		activity: newFileActivityStore(time.Now),
	}
	set.noAdmin = conf.NoAdminQueries
	// Without the log every question is refused; the rest of the service goes on.
	if set.questions, err = openQuestionLog(filepath.Join(dirs.data, questionsFolder), time.Now); err != nil {
		log.Printf("questions: %v", withoutPath(err))
	}
	// Without the audit log every privileged operation is refused.
	if set.priv, err = openPrivileged(dirs.data, conf.NoAdminQueries); err != nil {
		log.Printf("priv-audit: %v", withoutPath(err))
	}
	go set.priv.audit.RunTidy(ctx)
	var rec *recorder
	if !conf.NoHistory {
		rec, err = openRecorder(dirs.data, log.Printf, set.folderStates, recorderOptions{})
		if err != nil {
			log.Printf("history: %v", err)
			set.historyFailed = true
		} else {
			set.rec = rec
		}
	}
	go set.questions.run(ctx)
	stats := newCallStats(dirs.data)
	go stats.run(ctx)
	// It also removes what a run that crashed left behind.
	shadows := newKeeper(dirs.data, windowsShadowCalls, time.Now, log.Printf)
	set.shadows = shadows
	swept := make(chan struct{})
	go func() {
		defer close(swept)
		shadows.run(ctx)
	}()
	followers, served, recorded := make(chan struct{}), make(chan struct{}), make(chan struct{})
	var serveErr error
	go func() {
		defer close(followers)
		set.run(ctx)
	}()
	go func() {
		defer close(served)
		server := &servwire.Server{Handle: stats.measured(set.handle), Refused: set.refused, Log: log.Printf}
		serveErr = server.Serve(ctx, listener)
	}()
	recCtx, recCancel := context.WithCancel(context.Background())
	defer recCancel()
	if rec != nil {
		go func() {
			defer close(recorded)
			rec.run(recCtx)
		}()
	} else if conf.NoHistory {
		go func() {
			defer close(recorded)
			expireHistory(recCtx, dirs.data, time.Now, expireEvery, log.Printf)
		}()
	} else {
		close(recorded)
	}
	log.Printf("started, version %s", version)
	running := svc.Status{State: svc.Running, Accepts: svc.AcceptStop | svc.AcceptShutdown}
	states <- running
	var code uint32
	for stopping := false; !stopping; {
		select {
		case r := <-requests:
			switch r.Cmd {
			case svc.Interrogate:
				states <- running
			case svc.Stop, svc.Shutdown:
				stopping = true
			}
		case <-served:
			// Without the pipe the service is of no use: fail, and be restarted.
			log.Printf("pipe: %v", serveErr)
			code, stopping = 1, true
		}
	}
	states <- svc.Status{State: svc.StopPending, WaitHint: 30000}
	cancel()
	<-served
	<-swept
	shadows.close()
	recCancel()
	<-recorded
	<-followers
	log.Printf("stopped")
	return false, code
}
