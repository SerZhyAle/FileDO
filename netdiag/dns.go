package netdiag

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/netip"
	"slices"
	"sort"
	"strings"
	"time"
)

// DefaultDNSTimeout is applied when DNSOptions.Timeout is zero or negative.
const DefaultDNSTimeout = 5 * time.Second

// DNSOptions configures LookupDNS.
type DNSOptions struct {
	Timeout    time.Duration // default DefaultDNSTimeout (5s)
	RecordType string        // a|aaaa|cname|mx|ns|txt|ptr|all (default "all")
}

// DNSResult holds the records resolved for a host and elapsed query time.
type DNSResult struct {
	Host       string   `json:"host"`
	RecordType string   `json:"recordType"`
	A          []string `json:"a,omitempty"`
	AAAA       []string `json:"aaaa,omitempty"`
	CNAME      string   `json:"cname,omitempty"`
	MX         []string `json:"mx,omitempty"`
	NS         []string `json:"ns,omitempty"`
	TXT        []string `json:"txt,omitempty"`
	PTR        []string `json:"ptr,omitempty"`
	PrimaryPTR string   `json:"primaryPtr,omitempty"`
	// Unanswered are the record types of "all" for which no answer came in time.
	Unanswered []string `json:"unanswered,omitempty"`
	ElapsedMs  int64    `json:"elapsedMs"`
	Error      string   `json:"error,omitempty"`
}

type dnsResolver interface {
	LookupIP(ctx context.Context, network, host string) ([]net.IP, error)
	LookupCNAME(ctx context.Context, host string) (string, error)
	LookupMX(ctx context.Context, name string) ([]*net.MX, error)
	LookupNS(ctx context.Context, name string) ([]*net.NS, error)
	LookupTXT(ctx context.Context, name string) ([]string, error)
	LookupAddr(ctx context.Context, addr string) ([]string, error)
	LookupPrimaryAddr(ctx context.Context, addr string) (string, error)
}

type systemDNSResolver struct {
	*net.Resolver
}

func (systemDNSResolver) LookupPrimaryAddr(ctx context.Context, addr string) (string, error) {
	return lookupPrimaryAddrWindows(ctx, addr)
}

// LookupDNS resolves DNS records for host using Go's standard net.Resolver.
func LookupDNS(ctx context.Context, host string, opts DNSOptions) (DNSResult, error) {
	return lookupDNSWithResolver(ctx, systemDNSResolver{net.DefaultResolver}, host, opts)
}

func lookupDNSWithResolver(ctx context.Context, r dnsResolver, host string, opts DNSOptions) (DNSResult, error) {
	start := time.Now()
	trimmed := strings.TrimSpace(host)
	if trimmed == "" {
		return DNSResult{}, fmt.Errorf("host must not be empty")
	}
	rtype, err := normalizeRecordType(opts.RecordType)
	if err != nil {
		return DNSResult{}, err
	}
	res := DNSResult{
		Host:       trimmed,
		RecordType: rtype,
	}

	timeout := opts.Timeout
	if timeout <= 0 {
		timeout = DefaultDNSTimeout
	}
	qctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	finish := func(err error) (DNSResult, error) {
		res.ElapsedMs = time.Since(start).Milliseconds()
		if err != nil {
			res.Error = err.Error()
		}
		return res, err
	}

	switch rtype {
	case "a":
		ips, err := r.LookupIP(qctx, "ip4", trimmed)
		if err != nil {
			return finish(err)
		}
		res.A = sortedIPStrings(ips, true)
		return finish(nil)
	case "aaaa":
		ips, err := r.LookupIP(qctx, "ip6", trimmed)
		if err != nil {
			return finish(err)
		}
		res.AAAA = sortedIPStrings(ips, false)
		return finish(nil)
	case "cname":
		cname, err := r.LookupCNAME(qctx, trimmed)
		if err != nil {
			return finish(err)
		}
		res.CNAME = cname
		return finish(nil)
	case "mx":
		mxs, err := r.LookupMX(qctx, trimmed)
		if err != nil {
			return finish(err)
		}
		res.MX = formatMXRecords(mxs)
		return finish(nil)
	case "ns":
		nss, err := r.LookupNS(qctx, trimmed)
		if err != nil {
			return finish(err)
		}
		res.NS = sortedNSRecords(nss)
		return finish(nil)
	case "txt":
		txts, err := r.LookupTXT(qctx, trimmed)
		if err != nil {
			return finish(err)
		}
		res.TXT = txts
		return finish(nil)
	case "ptr":
		ptrs, primary, err := lookupPTR(qctx, r, trimmed)
		if err != nil {
			return finish(err)
		}
		res.PTR = ptrs
		res.PrimaryPTR = primary
		return finish(nil)
	default: // "all"
		if _, parseErr := netip.ParseAddr(trimmed); parseErr == nil {
			ptrs, primary, err := lookupPTR(qctx, r, trimmed)
			if err != nil {
				return finish(err)
			}
			res.PTR = ptrs
			res.PrimaryPTR = primary
			return finish(nil)
		}

		// Every type is asked at the same time. A name of the local network has only
		// addresses, and Windows waits its full time for the rest: once something is
		// known, what is still open gets dnsGrace and is named in Unanswered.
		type answer struct {
			i     int
			err   error
			found bool
		}
		asked := []struct {
			name string
			ask  func() (keep func(), found bool, err error)
		}{
			{"a", func() (func(), bool, error) {
				ips, err := r.LookupIP(qctx, "ip4", trimmed)
				list := sortedIPStrings(ips, true)
				return func() { res.A = list }, len(list) > 0, err
			}},
			{"aaaa", func() (func(), bool, error) {
				ips, err := r.LookupIP(qctx, "ip6", trimmed)
				list := sortedIPStrings(ips, false)
				return func() { res.AAAA = list }, len(list) > 0, err
			}},
			{"cname", func() (func(), bool, error) {
				cname, err := r.LookupCNAME(qctx, trimmed)
				return func() { res.CNAME = cname }, cname != "" && !sameDNSName(cname, trimmed), err
			}},
			{"mx", func() (func(), bool, error) {
				mxs, err := r.LookupMX(qctx, trimmed)
				list := formatMXRecords(mxs)
				return func() { res.MX = list }, len(list) > 0, err
			}},
			{"ns", func() (func(), bool, error) {
				nss, err := r.LookupNS(qctx, trimmed)
				list := sortedNSRecords(nss)
				return func() { res.NS = list }, len(list) > 0, err
			}},
			{"txt", func() (func(), bool, error) {
				txts, err := r.LookupTXT(qctx, trimmed)
				return func() { res.TXT = txts }, len(txts) > 0, err
			}},
		}
		answers := make(chan answer, len(asked))
		keeps := make([]func(), len(asked))
		for i := range asked {
			go func() {
				keep, found, err := asked[i].ask()
				keeps[i] = keep // read only after the answer has come
				answers <- answer{i, err, found && err == nil}
			}()
		}
		var (
			errs  = make([]error, len(asked))
			open  = make([]bool, len(asked))
			grace <-chan time.Time
			found bool
		)
		for i := range open {
			open[i] = true
		}
	wait:
		for range asked {
			select {
			case a := <-answers:
				if errors.Is(a.err, context.DeadlineExceeded) || isDNSTimeout(a.err) {
					errs[a.i] = a.err
					continue // stays open
				}
				open[a.i], errs[a.i] = false, a.err
				if a.found {
					keeps[a.i]()
					if !found {
						found, grace = true, time.After(dnsGrace)
					}
				}
			case <-grace:
				break wait
			case <-qctx.Done():
				break wait
			}
		}
		if ctx.Err() != nil {
			return finish(ctx.Err())
		}
		var firstErr error
		for i, a := range asked {
			if open[i] {
				res.Unanswered = append(res.Unanswered, a.name)
			}
			if firstErr == nil {
				firstErr = errs[i]
			}
		}
		if !found && qctx.Err() != nil {
			return finish(qctx.Err())
		}
		if !found && firstErr != nil {
			return finish(firstErr)
		}
		return finish(nil)
	}
}

// dnsGrace is how long the other record types are waited for after the first answer.
const dnsGrace = 2 * time.Second

func lookupPTR(ctx context.Context, r dnsResolver, addr string) ([]string, string, error) {
	type ptrOut struct {
		names []string
		err   error
	}
	type primaryOut struct {
		name string
		err  error
	}
	ptrCh := make(chan ptrOut, 1)
	primCh := make(chan primaryOut, 1)
	go func() {
		names, err := r.LookupAddr(ctx, addr)
		ptrCh <- ptrOut{names: names, err: err}
	}()
	go func() {
		name, err := r.LookupPrimaryAddr(ctx, addr)
		primCh <- primaryOut{name: name, err: err}
	}()
	p := <-ptrCh
	pr := <-primCh

	var ptrs []string
	if p.err == nil && len(p.names) > 0 {
		ptrs = sortedNames(p.names)
	}
	var primary string
	if pr.err == nil {
		primary = strings.TrimSpace(pr.name)
	}
	if len(ptrs) == 0 && primary == "" {
		if p.err != nil {
			return nil, "", p.err
		}
		if pr.err != nil {
			return nil, "", pr.err
		}
	}
	return ptrs, primary, nil
}

func isDNSTimeout(err error) bool {
	var d *net.DNSError
	return errors.As(err, &d) && d.IsTimeout
}

// sortedNames sorts names and drops repeats: a hosts file may give one address the same name many times.
func sortedNames(names []string) []string {
	sort.Strings(names)
	return slices.Compact(names)
}

func normalizeRecordType(raw string) (string, error) {
	t := strings.ToLower(strings.TrimSpace(raw))
	if t == "" {
		return "all", nil
	}
	switch t {
	case "a", "aaaa", "cname", "mx", "ns", "txt", "ptr", "all":
		return t, nil
	default:
		return "", fmt.Errorf("invalid DNS record type %q (expected a, aaaa, cname, mx, ns, txt, ptr, or all)", raw)
	}
}

func sortedIPStrings(ips []net.IP, v4 bool) []string {
	seen := make(map[string]bool, len(ips))
	out := make([]string, 0, len(ips))
	for _, ip := range ips {
		var s string
		if v4 {
			if ip4 := ip.To4(); ip4 != nil {
				s = ip4.String()
			}
		} else if ip.To4() == nil && len(ip) == net.IPv6len {
			s = ip.String()
		}
		if s == "" || seen[s] {
			continue
		}
		seen[s] = true
		out = append(out, s)
	}
	sort.Strings(out)
	return out
}

func formatMXRecords(mxs []*net.MX) []string {
	sorted := make([]*net.MX, 0, len(mxs))
	for _, mx := range mxs {
		if mx != nil {
			sorted = append(sorted, mx)
		}
	}
	sort.Slice(sorted, func(i, j int) bool {
		if sorted[i].Pref != sorted[j].Pref {
			return sorted[i].Pref < sorted[j].Pref
		}
		return sorted[i].Host < sorted[j].Host
	})
	out := make([]string, len(sorted))
	for i, mx := range sorted {
		out[i] = fmt.Sprintf("%d %s", mx.Pref, mx.Host)
	}
	return out
}

func sortedNSRecords(nss []*net.NS) []string {
	out := make([]string, 0, len(nss))
	for _, ns := range nss {
		if ns != nil && ns.Host != "" {
			out = append(out, ns.Host)
		}
	}
	sort.Strings(out)
	return out
}

func sameDNSName(a, b string) bool {
	return strings.EqualFold(strings.TrimSuffix(a, "."), strings.TrimSuffix(b, "."))
}
