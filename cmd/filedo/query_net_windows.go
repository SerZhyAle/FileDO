package main

import (
	"context"
	"fmt"
	"net"
	"net/netip"
	"strconv"
	"strings"
	"time"

	"filedo/netdiag"
	"filedo/procinfo"
)

const (
	queryDNSMinTimeout = 100 * time.Millisecond
	queryDNSMaxTimeout = 60 * time.Second
)

type queryPortEntry struct {
	netdiag.PortEntry
	Name           string `json:"name,omitempty"`
	Path           string `json:"path,omitempty"`
	CommandLine    string `json:"commandLine,omitempty"`
	DetailsRefused bool   `json:"detailsRefused,omitempty"`
}

type queryPortsArgs struct {
	filter   netdiag.PortFilter
	name     string
	free     bool
	freeOpts netdiag.FreePortOptions
}

// queryNetOptions walks "--opt value", "--opt=value" and bare flags, each at
// most once. Options named in flags take no value. Words that do not start with
// "-" are returned as positionals.
func queryNetOptions(args []string, flags map[string]bool, set func(key, val string) error, bad func(string) error) (map[string]bool, []string, error) {
	seen := map[string]bool{}
	var positional []string
	for i := 0; i < len(args); i++ {
		if !strings.HasPrefix(args[i], "-") {
			positional = append(positional, args[i])
			continue
		}
		key, inlineVal, hasEq := splitFlagToken(args[i])
		if seen[key] {
			return seen, nil, bad(fmt.Sprintf("Duplicate option %s", key))
		}
		seen[key] = true
		val := ""
		if flags[key] {
			if hasEq {
				return seen, nil, bad(key + " does not take a value")
			}
		} else {
			v, err := consumeFlagValue(args, &i, key, inlineVal, hasEq)
			if err != nil || strings.TrimSpace(v) == "" {
				return seen, nil, bad(key + " requires a value")
			}
			val = strings.TrimSpace(v)
		}
		if err := set(key, val); err != nil {
			return seen, nil, err
		}
	}
	return seen, positional, nil
}

func parseQueryPortNumber(val string) (uint16, bool) {
	n, err := strconv.ParseUint(strings.TrimSpace(val), 10, 16)
	return uint16(n), err == nil && n != 0
}

func parseQueryPortsArgs(args []string) (queryPortsArgs, error) {
	var parsed queryPortsArgs
	bad := func(msg string) error {
		return exitClassf(10, "%s. Expected [--listen] [--protocol <tcp|udp|all>] [--port <N>] [--pid <N>] [--name <exe>] [--address <ip>] [--free [--range <min-max>] [--host <ip>]]. Run filedo query help", msg)
	}
	protocol := ""
	seen, positional, err := queryNetOptions(args, map[string]bool{"--listen": true, "--free": true}, func(key, val string) error {
		switch key {
		case "--listen":
			parsed.filter.ListenOnly = true
		case "--free":
			parsed.free = true
		case "--protocol":
			protocol = strings.ToLower(val)
			if protocol != "tcp" && protocol != "udp" && protocol != "all" {
				return bad("--protocol must be tcp, udp or all")
			}
		case "--port":
			n, ok := parseQueryPortNumber(val)
			if !ok {
				return bad("--port must be between 1 and 65535")
			}
			parsed.filter.Port = n
		case "--pid":
			n, perr := strconv.ParseUint(val, 10, 32)
			if perr != nil || n == 0 {
				return bad("--pid must be a positive integer")
			}
			parsed.filter.PID = uint32(n)
		case "--name":
			parsed.name = val
		case "--address":
			if _, aerr := netip.ParseAddr(val); aerr != nil {
				return bad("--address must be an IP address")
			}
			parsed.filter.Address = val
		case "--range":
			lo, hi, found := strings.Cut(val, "-")
			min, minOK := parseQueryPortNumber(lo)
			max, maxOK := parseQueryPortNumber(hi)
			if !found || !minOK || !maxOK || min > max {
				return bad("--range must be <min-max> within 1..65535")
			}
			parsed.freeOpts.Min, parsed.freeOpts.Max = min, max
		case "--host":
			if _, herr := netip.ParseAddr(val); herr != nil && !strings.EqualFold(val, "localhost") {
				return bad("--host must be an IP address or localhost")
			}
			parsed.freeOpts.Host = val
		default:
			return bad(fmt.Sprintf("unknown option %q for query ports", key))
		}
		return nil
	}, bad)
	if err != nil {
		return parsed, err
	}
	if len(positional) > 0 {
		return parsed, bad(fmt.Sprintf("Unexpected argument %q", positional[0]))
	}
	if parsed.free {
		for _, key := range []string{"--listen", "--port", "--pid", "--name", "--address"} {
			if seen[key] {
				return parsed, bad("--free cannot be combined with " + key)
			}
		}
		if protocol == "all" {
			return parsed, bad("--free needs --protocol tcp or udp")
		}
		if protocol == "" {
			protocol = "tcp"
		}
		if parsed.freeOpts.Host == "" {
			parsed.freeOpts.Host = "127.0.0.1"
		}
		parsed.freeOpts.Protocol = protocol
		return parsed, nil
	}
	if seen["--range"] || seen["--host"] {
		return parsed, bad("--range and --host require --free")
	}
	parsed.filter.Protocol = protocol
	return parsed, nil
}

// queryPortOwners fills the owning program of each socket. It returns how many
// distinct processes stayed without details and how many were asked about.
func queryPortOwners(ctx context.Context, sockets []netdiag.PortEntry) ([]queryPortEntry, int, int, error) {
	snapshot, _, err := procinfo.Snapshot(ctx, procinfo.SnapshotOptions{IncludeDetails: true})
	if err != nil {
		return nil, 0, 0, err
	}
	byPID := make(map[uint32]procinfo.ProcessEntry, len(snapshot))
	for _, e := range snapshot {
		byPID[e.PID] = e
	}
	var owners []queryProcess
	index := map[uint32]int{}
	for _, s := range sockets {
		if _, done := index[s.PID]; done {
			continue
		}
		if e, ok := byPID[s.PID]; ok {
			index[s.PID] = len(owners)
			owners = append(owners, queryProcessFromEntry(e))
		}
	}
	unanswered := askProcessDetails(owners)
	items := make([]queryPortEntry, len(sockets))
	for i, s := range sockets {
		items[i] = queryPortEntry{PortEntry: s}
		if j, ok := index[s.PID]; ok {
			p := owners[j]
			items[i].Name, items[i].Path = p.Name, p.Path
			items[i].CommandLine, items[i].DetailsRefused = p.CommandLine, p.DetailsRefused
		}
	}
	return items, unanswered, len(owners), nil
}

func formatQueryPorts(items []queryPortEntry) []string {
	lines := []string{fmt.Sprintf("%d ports", len(items))}
	for _, p := range items {
		local := net.JoinHostPort(p.LocalAddress, strconv.Itoa(int(p.LocalPort)))
		remote := "-"
		if p.RemotePort != 0 {
			remote = net.JoinHostPort(p.RemoteAddress, strconv.Itoa(int(p.RemotePort)))
		}
		name := p.Name
		if name == "" {
			name = "-"
		}
		state := p.State
		if state == "" {
			state = "-"
		}
		lines = append(lines, fmt.Sprintf("%-3s  %-28s  %-28s  %-12s  %6d  %s", p.Protocol, local, remote, state, p.PID, name))
	}
	return lines
}

func queryPorts(ctx context.Context, args []string) (map[string]any, []string, error) {
	parsed, err := parseQueryPortsArgs(args)
	if err != nil {
		return nil, nil, err
	}
	if parsed.free {
		o := parsed.freeOpts
		port, ferr := netdiag.FindFreePort(ctx, o)
		if ferr != nil {
			if ctx.Err() != nil {
				return nil, nil, ctx.Err()
			}
			return nil, nil, exitClassf(15, "Find a free port: %v", ferr)
		}
		data := map[string]any{"freePort": port, "protocol": o.Protocol, "host": o.Host}
		return data, []string{strconv.Itoa(int(port))}, nil
	}

	sockets, err := netdiag.ListPorts(ctx, parsed.filter)
	if err != nil {
		if ctx.Err() != nil {
			return nil, nil, ctx.Err()
		}
		return nil, nil, exitClassf(15, "List ports: %v", err)
	}
	items, unanswered, owners, err := queryPortOwners(ctx, sockets)
	if err != nil {
		return nil, nil, err
	}
	total := len(items)
	if parsed.name != "" {
		kept := make([]queryPortEntry, 0, len(items))
		for _, item := range items {
			if procinfo.MatchName(item.Name, parsed.name) {
				kept = append(kept, item)
			}
		}
		items = kept
	}
	runNumber("total", total)
	runNumber("matched", len(items))
	lines := formatQueryPorts(items)
	data := map[string]any{"ports": items}
	if note := processDetailsNote(unanswered, owners, queryElevated()); note != "" {
		data["note"] = note
		lines = append(lines, note)
	}
	return data, lines, nil
}

func parseQueryAdaptersArgs(args []string) (netdiag.AdapterFilter, error) {
	var filter netdiag.AdapterFilter
	bad := func(msg string) error {
		return exitClassf(10, "%s. Expected [--all] [--match <text>]. Run filedo query help", msg)
	}
	_, positional, err := queryNetOptions(args, map[string]bool{"--all": true}, func(key, val string) error {
		switch key {
		case "--all":
			filter.All = true
		case "--match":
			filter.Match = val
		default:
			return bad(fmt.Sprintf("unknown option %q for query adapters", key))
		}
		return nil
	}, bad)
	if err == nil && len(positional) > 0 {
		err = bad(fmt.Sprintf("Unexpected argument %q", positional[0]))
	}
	return filter, err
}

func queryAdapters(ctx context.Context, args []string) (map[string]any, []string, error) {
	filter, err := parseQueryAdaptersArgs(args)
	if err != nil {
		return nil, nil, err
	}
	items, err := netdiag.ListAdapters(ctx, filter)
	if err != nil {
		if ctx.Err() != nil {
			return nil, nil, ctx.Err()
		}
		return nil, nil, exitClassf(15, "List adapters: %v", err)
	}
	lines := []string{fmt.Sprintf("%d adapters", len(items))}
	for _, a := range items {
		lines = append(lines, fmt.Sprintf("%s (%s, %s) %s", a.Name, a.Type, a.Status, a.MAC))
		for _, part := range []struct {
			label  string
			values []string
		}{{"IPv4", a.IPv4}, {"IPv6", a.IPv6}, {"Gateway", a.Gateways}, {"DNS", a.DNSServers}} {
			if len(part.values) > 0 {
				lines = append(lines, "  "+part.label+": "+strings.Join(part.values, ", "))
			}
		}
	}
	runNumber("total", len(items))
	runNumber("matched", len(items))
	return map[string]any{"adapters": items}, lines, nil
}

func parseQueryNeighborsArgs(args []string) ([]netip.Addr, error) {
	bad := func(msg string) error {
		return exitClassf(10, "%s. Expected [<ip>..]. Run filedo query help", msg)
	}
	_, positional, err := queryNetOptions(args, nil, func(key, _ string) error {
		return bad(fmt.Sprintf("unknown option %q for query neighbors", key))
	}, bad)
	if err != nil {
		return nil, err
	}
	filters := make([]netip.Addr, 0, len(positional))
	for _, raw := range positional {
		s := strings.TrimSpace(raw)
		addr, perr := netip.ParseAddr(s)
		if perr != nil {
			return nil, bad(fmt.Sprintf("invalid IP address %q", raw))
		}
		filters = append(filters, addr)
	}
	return filters, nil
}

func formatQueryNeighbors(items []netdiag.NeighborEntry) []string {
	lines := []string{fmt.Sprintf("%d neighbors", len(items))}
	for _, n := range items {
		mac := n.MAC
		if mac == "" {
			mac = "-"
		}
		iface := n.Interface
		if iface == "" {
			iface = strconv.FormatUint(uint64(n.InterfaceIndex), 10)
		}
		lines = append(lines, fmt.Sprintf("%-39s  %-17s  %-11s  %s", n.Address, mac, n.State, iface))
	}
	return lines
}

func queryNeighbors(ctx context.Context, args []string) (map[string]any, []string, error) {
	filters, err := parseQueryNeighborsArgs(args)
	if err != nil {
		return nil, nil, err
	}
	items, total, err := netdiag.ListNeighbors(ctx, filters)
	if err != nil {
		if ctx.Err() != nil {
			return nil, nil, ctx.Err()
		}
		return nil, nil, exitClassf(15, "List neighbors: %v", err)
	}
	runNumber("total", total)
	runNumber("matched", len(items))
	return map[string]any{"neighbors": items}, formatQueryNeighbors(items), nil
}

func parseQueryDNSArgs(args []string) (string, netdiag.DNSOptions, error) {
	opts := netdiag.DNSOptions{RecordType: "all"}
	bad := func(msg string) error {
		return exitClassf(10, "%s. Expected <host> [--type <a|aaaa|cname|mx|ns|txt|ptr|all>] [--timeout <dur>]. Run filedo query help", msg)
	}
	_, positional, err := queryNetOptions(args, nil, func(key, val string) error {
		switch key {
		case "--type":
			switch t := strings.ToLower(val); t {
			case "a", "aaaa", "cname", "mx", "ns", "txt", "ptr", "all":
				opts.RecordType = t
			default:
				return bad("--type must be a, aaaa, cname, mx, ns, txt, ptr or all")
			}
		case "--timeout":
			d, derr := time.ParseDuration(val)
			if derr != nil || d < queryDNSMinTimeout || d > queryDNSMaxTimeout {
				return bad(fmt.Sprintf("--timeout must be between %s and %s", queryDNSMinTimeout, queryDNSMaxTimeout))
			}
			opts.Timeout = d
		default:
			return bad(fmt.Sprintf("unknown option %q for query dns", key))
		}
		return nil
	}, bad)
	if err != nil {
		return "", opts, err
	}
	if len(positional) != 1 || strings.TrimSpace(positional[0]) == "" {
		return "", opts, bad("query dns needs exactly one host")
	}
	host := strings.TrimSpace(positional[0])
	if opts.RecordType == "ptr" {
		if _, perr := netip.ParseAddr(host); perr != nil {
			return "", opts, bad("--type ptr needs an IP address")
		}
	}
	return host, opts, nil
}

func queryDNS(ctx context.Context, args []string) (map[string]any, []string, error) {
	host, opts, err := parseQueryDNSArgs(args)
	if err != nil {
		return nil, nil, err
	}
	res, lerr := netdiag.LookupDNS(ctx, host, opts)
	if ctx.Err() != nil {
		return nil, nil, ctx.Err()
	}
	lines := []string{fmt.Sprintf("%s (%s, %d ms)", res.Host, res.RecordType, res.ElapsedMs)}
	add := func(label string, values ...string) {
		for _, v := range values {
			if v != "" {
				lines = append(lines, fmt.Sprintf("%-5s  %s", label, v))
			}
		}
	}
	add("A", res.A...)
	add("AAAA", res.AAAA...)
	add("CNAME", res.CNAME)
	add("MX", res.MX...)
	add("NS", res.NS...)
	add("TXT", res.TXT...)
	add("PTR", res.PTR...)
	if res.PrimaryPTR != "" {
		lines = append(lines, "Primary: "+res.PrimaryPTR)
	}
	if len(res.Unanswered) > 0 {
		lines = append(lines, "No answer in time: "+strings.ToUpper(strings.Join(res.Unanswered, ", ")))
	}
	data := map[string]any{"dns": res}
	if lerr != nil {
		return data, lines, exitClassf(15, "Resolve %s: %v", host, lerr)
	}
	return data, lines, nil
}
