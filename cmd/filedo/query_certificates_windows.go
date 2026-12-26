package main

import (
	"context"
	"crypto/sha1"
	"crypto/x509"
	"errors"
	"fmt"
	"slices"
	"sort"
	"strings"
	"unsafe"

	"golang.org/x/sys/windows"
)

// queryCertificate is the public part of one certificate of a store. A private
// key is never opened, so none can be printed.
type queryCertificate struct {
	Subject    string `json:"subject"`
	Issuer     string `json:"issuer"`
	Thumbprint string `json:"thumbprint"` // SHA-1 of the certificate, as Windows shows it
	NotBefore  string `json:"notBefore,omitempty"`
	NotAfter   string `json:"notAfter,omitempty"`
	Expired    bool   `json:"expired"`
	Message    string `json:"message,omitempty"`
}

// queryCertificates lists one certificate store of this user or the computer
// (FILEDO-1452). The store is opened read-only and must already exist: a name
// typed wrong is "not there", never a new empty store.
func queryCertificates(ctx context.Context, args []string) (map[string]any, []string, error) {
	set, err := parseQueryArgs("certificates", args, []string{"--store", "--subject", "--scope"}, nil, 0)
	if err != nil {
		return nil, nil, err
	}
	scope, err := set.oneOf("certificates", "--scope", "user", "user", "machine")
	if err != nil {
		return nil, nil, err
	}
	store := strings.TrimSpace(set.values["--store"])
	if store == "" {
		store = "My"
	}
	// A backslash would name another account's or a service's store.
	if strings.ContainsAny(store, `\/`) {
		return nil, nil, exitClassf(10, "query certificates: --store takes a store name such as My or Root, not %q", store)
	}
	raw, err := queryStoreCertificates(ctx, store, scope)
	if err != nil {
		return nil, nil, err
	}

	want := set.values["--subject"]
	items := make([]queryCertificate, 0)
	now := inspectNow()
	for _, der := range raw {
		c := queryCertificate{Thumbprint: fmt.Sprintf("%X", sha1.Sum(der))}
		if parsed, perr := x509.ParseCertificate(der); perr != nil {
			c.Message = "the certificate could not be decoded: " + perr.Error()
		} else {
			c.Subject, c.Issuer = parsed.Subject.String(), parsed.Issuer.String()
			c.NotBefore, c.NotAfter = queryTime(parsed.NotBefore), queryTime(parsed.NotAfter)
			c.Expired = now.After(parsed.NotAfter)
		}
		// One that could not be decoded stays in every answer: it may be the one asked for.
		if want != "" && c.Message == "" && !queryContains(want, c.Subject) {
			continue
		}
		items = append(items, c)
	}
	sort.Slice(items, func(i, j int) bool {
		a, b := strings.ToLower(items[i].Subject), strings.ToLower(items[j].Subject)
		if a != b {
			return a < b
		}
		return items[i].Thumbprint < items[j].Thumbprint
	})

	lines := []string{fmt.Sprintf("%d certificates in the %s store %s", len(items), scope, store)}
	for _, c := range items {
		if c.Message != "" {
			lines = append(lines, c.Thumbprint+"  "+c.Message)
			continue
		}
		note := ""
		if c.Expired {
			note = "  (expired)"
		}
		lines = append(lines, fmt.Sprintf("%s  %s .. %s%s  %s  (issued by %s)",
			c.Thumbprint, c.NotBefore, c.NotAfter, note, c.Subject, c.Issuer))
	}
	runNumber("total", len(raw))
	runNumber("matched", len(items))
	return map[string]any{"scope": scope, "store": store, "certificates": items}, lines, nil
}

// queryStoreCertificates returns a copy of every certificate of the store.
func queryStoreCertificates(ctx context.Context, store, scope string) ([][]byte, error) {
	name, err := windows.UTF16PtrFromString(store)
	if err != nil {
		return nil, exitClassf(10, "query certificates: %q is not a store name", store)
	}
	location := uint32(windows.CERT_SYSTEM_STORE_CURRENT_USER)
	if scope == "machine" {
		location = windows.CERT_SYSTEM_STORE_LOCAL_MACHINE
	}
	h, err := windows.CertOpenStore(windows.CERT_STORE_PROV_SYSTEM, 0, 0,
		location|windows.CERT_STORE_OPEN_EXISTING_FLAG|windows.CERT_STORE_READONLY_FLAG,
		uintptr(unsafe.Pointer(name)))
	if err != nil {
		if errors.Is(err, windows.ERROR_FILE_NOT_FOUND) {
			return nil, exitClassf(11, "query certificates: the %s store %q does not exist", scope, store)
		}
		return nil, fmt.Errorf("open the %s certificate store %q: %w", scope, store, err)
	}
	defer windows.CertCloseStore(h, 0)

	var all [][]byte
	var cert *windows.CertContext
	for {
		// The call frees the previous context, also when the walk ends.
		cert, err = windows.CertEnumCertificatesInStore(h, cert)
		if cert == nil {
			if err != nil && !errors.Is(err, windows.Errno(windows.CRYPT_E_NOT_FOUND)) &&
				!errors.Is(err, windows.ERROR_NO_MORE_FILES) {
				return nil, fmt.Errorf("read the %s certificate store %q: %w", scope, store, err)
			}
			return all, nil
		}
		if ctx.Err() != nil {
			windows.CertFreeCertificateContext(cert)
			return nil, ctx.Err()
		}
		all = append(all, slices.Clone(unsafe.Slice(cert.EncodedCert, cert.Length)))
	}
}
