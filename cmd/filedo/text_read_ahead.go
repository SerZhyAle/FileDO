package main

import (
	"fmt"
	"os"
	"runtime"
)

// A list of files is read ahead by a few workers, while the answer is put
// together in the order of the list (FILEDO-1394).
const (
	readTextAheadFiles   = 32      // files in work or waiting for their turn
	readTextAheadMaxFile = 1 << 20 // a larger file is read when its turn comes
)

type readTextLoaded struct {
	norm string
	f    *readTextFile
	err  error
}

type readTextAhead struct {
	o     *readTextOpts
	ready []chan *readTextLoaded // nil without read-ahead
	room  chan struct{}
	quit  chan struct{}
}

func newReadTextAhead(o *readTextOpts) *readTextAhead {
	a := &readTextAhead{o: o}
	workers := min(8, runtime.GOMAXPROCS(0), len(o.targets))
	if workers < 2 || len(o.targets) < 4 || o.window {
		return a
	}
	a.ready = make([]chan *readTextLoaded, len(o.targets))
	for i := range a.ready {
		a.ready[i] = make(chan *readTextLoaded, 1)
	}
	a.room, a.quit = make(chan struct{}, readTextAheadFiles), make(chan struct{})
	next := make(chan int)
	go func() {
		defer close(next)
		for i := range a.ready {
			select {
			case a.room <- struct{}{}:
			case <-a.quit:
				return
			}
			select {
			case next <- i:
			case <-a.quit:
				return
			}
		}
	}()
	for range workers {
		go func() {
			for i := range next {
				a.ready[i] <- a.read(i)
			}
		}()
	}
	return a
}

// read loads one file that is there, regular and small. It returns nil for every
// other one: load then takes the ordinary way, with its checks and refusals.
func (a *readTextAhead) read(i int) (l *readTextLoaded) {
	defer func() {
		if recover() != nil {
			l = nil // the ordinary way meets it again and reports it
		}
	}()
	if terr := a.o.targets[i].err; terr != nil {
		return &readTextLoaded{a.o.targets[i].path, nil, terr}
	}
	norm, err := normalizeInspectTarget(a.o.targets[i].path)
	if err != nil {
		return nil
	}
	info, err := os.Stat(norm)
	if err != nil || !info.Mode().IsRegular() || info.Size() > readTextAheadMaxFile {
		return nil
	}
	whole := !a.o.parts(a.o.targets[i])[0].sliced()
	f, err := loadReadTextWhole(a.o, norm, info, whole)
	return &readTextLoaded{norm, f, err}
}

// load returns file i. The files are asked for in the order of the list.
func (a *readTextAhead) load(i int, wholeFile bool) (*readTextFile, error) {
	if a.ready != nil {
		l := <-a.ready[i]
		<-a.room
		if l != nil {
			runStep("read", fmt.Sprintf("Reading text file %s", l.norm))
			return l.f, l.err
		}
	}
	if terr := a.o.targets[i].err; terr != nil {
		return nil, terr
	}
	return loadReadTextFile(a.o, a.o.targets[i].path, wholeFile)
}

func (a *readTextAhead) stop() {
	if a.quit != nil {
		close(a.quit)
	}
}
