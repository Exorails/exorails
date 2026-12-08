package service

import "strings"

// publicMailDomains are providers anyone can get an address at. A company
// cannot let such a domain join on its own, and a work email is expected
// where the copy says so.
var publicMailDomains = map[string]bool{
	"gmail.com": true, "googlemail.com": true, "yahoo.com": true, "yahoo.fr": true, "hotmail.com": true, "hotmail.fr": true,
	"outlook.com": true, "outlook.fr": true, "live.com": true, "live.fr": true, "msn.com": true, "icloud.com": true, "me.com": true,
	"aol.com": true, "proton.me": true, "protonmail.com": true, "pm.me": true, "gmx.com": true, "gmx.fr": true, "gmx.de": true,
	"orange.fr": true, "wanadoo.fr": true, "free.fr": true, "sfr.fr": true, "laposte.net": true, "bbox.fr": true, "yandex.com": true, "mail.com": true,
}

// IsPublicMailDomain reports whether domain belongs to a shared mail provider.
func IsPublicMailDomain(domain string) bool {
	return publicMailDomains[strings.ToLower(strings.TrimSpace(domain))]
}

// DomainOf returns the lowercase domain of an address, or "".
func DomainOf(email string) string {
	if i := strings.LastIndex(email, "@"); i > 0 && i < len(email)-1 {
		return strings.ToLower(email[i+1:])
	}
	return ""
}
