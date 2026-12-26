//go:build windows

package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"filedo/shadowcopy"
)

const (
	shadowFile = "shadow.json"

	shadowIdle    = time.Minute      // a copy without a reader is removed after this
	shadowMaxAge  = 10 * time.Minute // older than this it is removed when its last reader leaves
	shadowSweep   = 5 * time.Second
	shadowMinFree = 2 << 30
)

var errShadowRoom = errors.New("no room for a shadow copy without pushing older ones out")

// shadowCalls are the calls to Windows the keeper makes.
type shadowCalls struct {
	volume func(root string) (string, error)
	make   func(root string) (shadowcopy.Copy, error)
	list   func(volume string) ([]shadowcopy.Copy, error)
	remove func(id string) error
	space  func(volume string) (shadowcopy.Space, error)
}

var windowsShadowCalls = shadowCalls{
	volume: shadowcopy.VolumeName,
	make:   shadowcopy.Make,
	list:   shadowcopy.List,
	remove: shadowcopy.Remove,
	space:  shadowcopy.SpaceOf,
}

// pendingCopy is what is written before a copy is asked for, so that a copy
// whose id was never written can be told from the others after a crash.
type pendingCopy struct {
	Volume string    `json:"volume"`
	Time   time.Time `json:"time"`
	Before []string  `json:"before"`
}

// shadowState is the contents of shadow.json: the copies the service made and
// has not removed, and the one it is making.
type shadowState struct {
	Made    []string     `json:"made,omitempty"`
	Pending *pendingCopy `json:"pending,omitempty"`
}

type heldCopy struct {
	copy    shadowcopy.Copy
	readers int
	idle    time.Time // when the last reader left
}

// keeper holds the shadow copies of the service: at most one usable copy of a
// volume, and it makes one at a time. It never removes a copy it did not make.
type keeper struct {
	path  string
	calls shadowCalls
	now   func() time.Time
	logf  func(format string, args ...any)

	making chan struct{} // taken while a copy is made or a crash is cleaned up

	mu      sync.Mutex
	usable  map[string]*heldCopy // by volume
	held    map[string]*heldCopy // every copy not yet removed, by id
	pending *pendingCopy
	stopped bool
}

// newKeeper takes over what shadow.json of the data folder names. Nothing is
// asked of Windows until sweep or acquire.
func newKeeper(data string, calls shadowCalls, now func() time.Time, logf func(string, ...any)) *keeper {
	k := &keeper{
		path: filepath.Join(data, shadowFile), calls: calls, now: now, logf: logf,
		making: make(chan struct{}, 1),
		usable: map[string]*heldCopy{}, held: map[string]*heldCopy{},
	}
	raw, err := os.ReadFile(k.path)
	if errors.Is(err, fs.ErrNotExist) {
		return k
	}
	var state shadowState
	if err == nil {
		err = json.Unmarshal(raw, &state)
	}
	if err != nil {
		// Without it nothing is known to be ours, so nothing is removed.
		logf("shadow: %s cannot be read: %v", shadowFile, withoutPath(err))
		return k
	}
	for _, id := range state.Made {
		k.held[id] = &heldCopy{copy: shadowcopy.Copy{ID: id}}
	}
	k.pending = state.Pending
	return k
}

// run cleans up after a crash, then removes copies as their time comes.
func (k *keeper) run(ctx context.Context) {
	tick := time.NewTicker(shadowSweep)
	defer tick.Stop()
	for {
		k.sweep()
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		}
	}
}

// sweep removes every copy whose time has come. It does not wait for a copy
// that is being made.
func (k *keeper) sweep() {
	select {
	case k.making <- struct{}{}:
		k.recover()
		<-k.making
	default:
	}
	k.mu.Lock()
	defer k.mu.Unlock()
	k.removeDue()
}

// acquire gives a copy of the volume of root that was made at notBefore or
// later, the start of the caller's run. release must be called when the reading
// ends; the copy is not removed before that.
func (k *keeper) acquire(ctx context.Context, root string, notBefore time.Time) (shadowcopy.Copy, func(), error) {
	var none shadowcopy.Copy
	volume, err := k.calls.volume(root)
	if err != nil {
		return none, nil, err
	}
	select {
	case k.making <- struct{}{}:
	case <-ctx.Done():
		return none, nil, ctx.Err()
	}
	defer func() { <-k.making }()
	if err := ctx.Err(); err != nil {
		return none, nil, err
	}

	k.mu.Lock()
	if k.stopped {
		k.mu.Unlock()
		return none, nil, errors.New("the service is stopping")
	}
	if h := k.usable[volume]; h != nil && !h.copy.Made.Before(notBefore) && !k.due(h) {
		release := k.reader(h)
		k.mu.Unlock()
		return h.copy, release, nil
	}
	k.mu.Unlock()

	// A crash not yet cleaned up would be forgotten by writing the next one.
	k.recover()
	before, err := k.allowed(volume)
	if err != nil {
		return none, nil, err
	}

	k.mu.Lock()
	if k.pending != nil {
		k.mu.Unlock()
		return none, nil, errors.New("the copy of an earlier run is not cleaned up yet")
	}
	k.pending = &pendingCopy{Volume: volume, Time: k.now().Truncate(time.Second), Before: before}
	if err := k.save(); err != nil {
		k.pending = nil
		k.mu.Unlock()
		return none, nil, fmt.Errorf("%s: %w", shadowFile, withoutPath(err))
	}
	k.mu.Unlock()

	// It cannot be cancelled: the result is always received.
	made, err := k.calls.make(root)

	k.mu.Lock()
	defer k.mu.Unlock()
	k.pending = nil
	if err != nil {
		// It left no copy. A new one in the list now is another program's, which
		// may be the very reason of the failure.
		k.remember()
		return none, nil, err
	}
	h := &heldCopy{copy: made}
	k.held[made.ID] = h
	if err := ctx.Err(); err != nil || k.stopped {
		k.drop(made.ID)
		return none, nil, errors.Join(errors.New("nobody waits for the copy"), err)
	}
	old := k.usable[volume]
	k.usable[volume] = h
	release := k.reader(h)
	if old != nil && old.readers == 0 {
		k.drop(old.copy.ID)
	}
	k.remember()
	return made, release, nil
}

// close removes every copy, at the stop of the service. It waits for a copy
// that is being made.
func (k *keeper) close() {
	k.mu.Lock()
	k.stopped = true
	k.mu.Unlock()
	k.making <- struct{}{}
	defer func() { <-k.making }()
	k.recover()
	k.mu.Lock()
	defer k.mu.Unlock()
	for id := range k.held {
		k.drop(id)
	}
}

// allowed refuses a copy that could push older ones out, and gives the ids of
// the copies the volume has.
func (k *keeper) allowed(volume string) ([]string, error) {
	space, err := k.calls.space(volume)
	if err != nil {
		return nil, fmt.Errorf("room for shadow copies: %w", err)
	}
	copies, err := k.calls.list(volume)
	if err != nil {
		return nil, fmt.Errorf("list of shadow copies: %w", err)
	}
	full := len(copies) > 0 && (space.Max == 0 || float64(space.Used) > 0.8*float64(space.Max))
	if space.Free < shadowMinFree || full {
		k.logf("shadow: refused, %d MB free, %d copies using %d of %d MB", space.Free>>20, len(copies), space.Used>>20, space.Max>>20)
		return nil, errShadowRoom
	}
	ids := make([]string, 0, len(copies))
	for _, c := range copies {
		ids = append(ids, c.ID)
	}
	return ids, nil
}

// recover removes the copy of a making that was never finished: it is not in
// the list written before, is not older, and comes from the same provider. The
// caller holds making.
func (k *keeper) recover() {
	k.mu.Lock()
	p := k.pending
	k.mu.Unlock()
	if p == nil {
		return
	}
	copies, err := k.calls.list(p.Volume)
	if err != nil {
		k.logf("shadow: clean up: %v", err)
		return
	}
	k.mu.Lock()
	defer k.mu.Unlock()
	for _, c := range copies {
		known := slices.ContainsFunc(p.Before, func(id string) bool { return strings.EqualFold(id, c.ID) })
		if known || c.Made.Before(p.Time) || !strings.EqualFold(c.Provider, shadowcopy.SystemProvider) {
			continue
		}
		if k.held[c.ID] == nil {
			k.held[c.ID] = &heldCopy{copy: c}
		}
	}
	k.pending = nil
	k.remember()
	k.removeDue()
}

// due reports a copy without a reader whose time has come.
func (k *keeper) due(h *heldCopy) bool {
	now := k.now()
	return h.readers == 0 && (now.Sub(h.idle) >= shadowIdle || now.Sub(h.copy.Made) >= shadowMaxAge)
}

// removeDue is called with mu held.
func (k *keeper) removeDue() {
	for id, h := range k.held {
		// A copy that is not the usable one goes as soon as it has no reader.
		if h.readers == 0 && (k.usable[h.copy.Volume] != h || k.due(h)) {
			k.drop(id)
		}
	}
}

// reader counts one more reader in; it is called with mu held.
func (k *keeper) reader(h *heldCopy) func() {
	h.readers++
	return sync.OnceFunc(func() {
		k.mu.Lock()
		defer k.mu.Unlock()
		h.readers--
		h.idle = k.now()
		k.removeDue()
	})
}

// drop removes one copy; it is called with mu held. A copy Windows did not
// remove stays in the list and is tried again.
func (k *keeper) drop(id string) {
	h := k.held[id]
	if k.usable[h.copy.Volume] == h {
		delete(k.usable, h.copy.Volume)
	}
	if err := k.calls.remove(id); err != nil {
		k.logf("shadow: remove: %v", err)
		return
	}
	delete(k.held, id)
	k.remember()
}

// remember saves and only logs a failure: the copies are still held in memory.
func (k *keeper) remember() {
	if err := k.save(); err != nil {
		k.logf("shadow: %s: %v", shadowFile, withoutPath(err))
	}
}

// save writes shadow.json, or removes it when there is nothing to remember. It
// is called with mu held.
func (k *keeper) save() error {
	if len(k.held) == 0 && k.pending == nil {
		if err := os.Remove(k.path); !errors.Is(err, fs.ErrNotExist) {
			return err
		}
		return nil
	}
	state := shadowState{Pending: k.pending}
	for id := range k.held {
		state.Made = append(state.Made, id)
	}
	slices.Sort(state.Made)
	raw, err := json.Marshal(state)
	if err != nil {
		return err
	}
	tmp := k.path + ".tmp"
	f, err := os.OpenFile(tmp, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
	if err != nil {
		return err
	}
	_, err = f.Write(raw)
	if err = errors.Join(err, f.Sync(), f.Close()); err != nil {
		return err
	}
	return os.Rename(tmp, k.path)
}
