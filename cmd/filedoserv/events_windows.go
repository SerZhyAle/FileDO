//go:build windows

package main

import (
	"context"
	"encoding/json"
	"errors"

	"filedo/cmdmask"
	"filedo/servwire"
	"filedo/winevents"
)

// eventLogs are the two facts the service takes from Windows about its logs; a
// nil member is Windows itself.
type eventLogs struct {
	name func(string) (string, error)
	read func(ctx context.Context, channel, filter string, limit int) ([]winevents.Event, bool, error)
}

func readEvents(ctx context.Context, channel, filter string, limit int) ([]winevents.Event, bool, error) {
	// Masked: the caller could not have read the text, and it may hold a password.
	r := winevents.NewReader(cmdmask.Mask)
	defer r.Close()
	return r.Read(ctx, channel, filter, limit)
}

// events answers with the service's own rights about one log. The list of
// refused logs is applied to the name Windows returns, and to the asked one.
func (v *volumeSet) events(ctx context.Context, req *servwire.Request) *servwire.Answer {
	name, read := v.logs.name, v.logs.read
	if name == nil {
		name = winevents.ChannelName
	}
	if read == nil {
		read = readEvents
	}
	if winevents.Refused(req.Channel) {
		return servwire.Refuse(servwire.RefusalNotAllowed)
	}
	channel, err := name(req.Channel)
	switch {
	case errors.Is(err, winevents.ErrChannelNotFound):
		return servwire.Refuse(servwire.RefusalNotFound)
	case err != nil:
		return servwire.Refuse(servwire.RefusalFailed)
	case winevents.Refused(channel):
		return servwire.Refuse(servwire.RefusalNotAllowed)
	}
	filter, err := winevents.Filter{Source: req.Source, Levels: req.Levels, IDs: req.EventIDs, From: *req.From, To: *req.To}.Query()
	if err != nil {
		return servwire.Refuse(servwire.RefusalBadRequest)
	}
	found, more, err := read(ctx, channel, filter, min(req.Limit, winevents.MaxLimit))
	if err != nil {
		return servwire.Refuse(servwire.RefusalFailed)
	}
	out := &servwire.Events{Events: []winevents.Event{}, Truncated: more}
	size := 0
	for _, e := range found {
		// An entry names its own log; a forwarded one keeps the first.
		if winevents.Refused(e.Log) {
			return servwire.Refuse(servwire.RefusalNotAllowed)
		}
		data, err := json.Marshal(e)
		if err != nil {
			return servwire.Refuse(servwire.RefusalFailed)
		}
		if size += len(data) + 1; size > servwire.MaxEventBytes || len(out.Events) == winevents.MaxLimit {
			out.Truncated = true
			break
		}
		out.Events = append(out.Events, e)
	}
	return &servwire.Answer{Protocol: servwire.Protocol, OK: true, Events: out}
}
