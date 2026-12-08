package mailer

import (
	"fmt"
	"html"
	"strconv"
	"strings"
)

// The email design, ported from design/emails. It is the app's
// system rendered with what email clients actually support: tables, inline
// styles, system fonts, no images and no JavaScript. Georgia stands in for
// Cormorant, Helvetica for Schibsted and Courier for IBM Plex Mono.
const (
	inkColor   = "#15161a"
	textColor  = "#3b3d44"
	dimColor   = "#6b6e76"
	hairColor  = "#e4e5e8"
	paperColor = "#ffffff"
	groundHex  = "#f4f4f5"
	accentHex  = "#0a2fff"

	serifFont = "Georgia,'Times New Roman',serif"
	sansFont  = "Helvetica,Arial,sans-serif"
	monoFont  = "'Courier New',Courier,monospace"
)

// row is one line of a two-column table: a label on the left, a value set in
// mono on the right. Total marks the closing figure of a receipt or a bill.
type row struct {
	Label string
	Value string
	Total bool
}

// doc accumulates one email. Every block appends to both renderings at once
// so the plain-text part can never drift from the HTML one.
type doc struct {
	subject   string
	preheader string
	eyebrow   string
	title     string
	reason    string
	optOut    string
	html      strings.Builder
	text      strings.Builder
}

// newDoc starts an email. reason is the footer line saying why it was sent;
// optOut labels the first footer link, which security notices and receipts
// keep as plain settings because they are always sent.
func newDoc(subject, preheader, eyebrow, title, reason string) *doc {
	return &doc{subject: subject, preheader: preheader, eyebrow: eyebrow, title: title, reason: reason, optOut: "Notification settings"}
}

func esc(s string) string { return html.EscapeString(s) }

// p adds a paragraph.
func (d *doc) p(text string) {
	d.text.WriteString(text + "\n\n")
	d.html.WriteString(`<p style="margin:0 0 20px;font-family:` + sansFont + `;font-size:15px;line-height:23px;mso-line-height-rule:exactly;color:` + textColor + `">` + esc(text) + `</p>`)
}

// pEnd adds the closing paragraph, which carries no bottom margin: the card
// supplies the space below it.
func (d *doc) pEnd(text string) {
	d.text.WriteString(text + "\n\n")
	d.html.WriteString(`<p style="margin:0;font-family:` + sansFont + `;font-size:15px;line-height:23px;mso-line-height-rule:exactly;color:` + textColor + `">` + esc(text) + `</p>`)
}

// pInk adds a paragraph whose opening clause is set in ink, the way the
// design opens a warning or a condition.
func (d *doc) pInk(lead, rest string) {
	d.text.WriteString(lead + " " + rest + "\n\n")
	d.html.WriteString(`<p style="margin:0 0 20px;font-family:` + sansFont + `;font-size:15px;line-height:23px;mso-line-height-rule:exactly;color:` + textColor + `"><span style="color:` + inkColor + `">` + esc(lead) + `</span> ` + esc(rest) + `</p>`)
}

// pLink adds a paragraph closing on a link.
func (d *doc) pLink(text, label, url string) {
	d.text.WriteString(text + " " + label + ": " + url + "\n\n")
	d.html.WriteString(`<p style="margin:0 0 20px;font-family:` + sansFont + `;font-size:15px;line-height:23px;mso-line-height-rule:exactly;color:` + textColor + `">` + esc(text) + ` <a href="` + esc(url) + `" style="color:` + accentHex + `">` + esc(label) + `</a>.</p>`)
}

// button adds the single dark call to action.
func (d *doc) button(label, url string) {
	d.text.WriteString(label + ": " + url + "\n\n")
	d.html.WriteString(`<table role="presentation" cellpadding="0" cellspacing="0" border="0" style="border-collapse:collapse"><tbody><tr><td bgcolor="` + inkColor + `" style="background-color:` + inkColor + `;padding:12px 18px"><a href="` + esc(url) + `" style="display:block;font-family:` + sansFont + `;font-size:14px;font-weight:bold;line-height:18px;color:` + paperColor + `;text-decoration:none">` + esc(label) + `</a></td></tr></tbody></table>`)
}

// urlBox prints an address in full under a label, for the reader whose
// client swallows the button.
func (d *doc) urlBox(label, url string) {
	d.rule()
	d.label(label)
	d.text.WriteString(url + "\n\n")
	d.html.WriteString(`<table role="presentation" cellpadding="0" cellspacing="0" border="0" width="100%" style="border-collapse:collapse;width:100%"><tbody><tr><td style="border:1px solid ` + hairColor + `;padding:14px 16px;font-family:` + monoFont + `;font-size:13px;line-height:20px;mso-line-height-rule:exactly;color:` + accentHex + `;word-break:break-all">` + esc(url) + `</td></tr></tbody></table>`)
	d.gap(22)
}

// label writes an eyebrow inside the card.
func (d *doc) label(text string) {
	d.text.WriteString(strings.ToUpper(text) + "\n")
	d.html.WriteString(`<div style="font-family:` + monoFont + `;font-size:11px;line-height:14px;letter-spacing:1px;text-transform:uppercase;color:` + dimColor + `;padding-bottom:10px">` + esc(text) + `</div>`)
}

// rows adds a two-column table closed by a hairline.
func (d *doc) rows(rs ...row) {
	d.html.WriteString(`<table role="presentation" cellpadding="0" cellspacing="0" border="0" width="100%" style="border-collapse:collapse;width:100%"><tbody>`)
	for _, r := range rs {
		d.text.WriteString(r.Label + ": " + r.Value + "\n")
		color, weight := textColor, ""
		if r.Total {
			color, weight = inkColor, "font-weight:bold;"
		}
		d.html.WriteString(`<tr><td style="padding:9px 0;border-top:1px solid ` + hairColor + `;font-family:` + sansFont + `;font-size:14px;line-height:20px;color:` + textColor + `">` + esc(r.Label) +
			`</td><td align="right" style="padding:9px 0;border-top:1px solid ` + hairColor + `;font-family:` + monoFont + `;font-size:13px;line-height:20px;color:` + color + `;` + weight + `">` + esc(r.Value) + `</td></tr>`)
	}
	d.html.WriteString(`<tr><td colspan="2" height="1" bgcolor="` + hairColor + `" style="height:1px;line-height:1px;font-size:0;background-color:` + hairColor + `">&nbsp;</td></tr></tbody></table>`)
	d.text.WriteString("\n")
	d.gap(24)
}

// meter draws the usage bar and the mono line under it. used and total are
// counts; right is the note set against the right edge.
func (d *doc) meter(used, total int64, right string) {
	pct := 0
	if total > 0 {
		pct = int(used * 100 / total)
	}
	if pct > 100 {
		pct = 100
	}
	left := group(used) + " of " + group(total) + " calls"
	d.text.WriteString(left + " — " + right + "\n\n")
	d.html.WriteString(`<table role="presentation" cellpadding="0" cellspacing="0" border="0" width="100%" style="border-collapse:collapse;width:100%"><tbody><tr>`)
	if pct > 0 {
		d.html.WriteString(`<td width="` + strconv.Itoa(pct) + `%" height="8" bgcolor="` + inkColor + `" style="width:` + strconv.Itoa(pct) + `%;height:8px;line-height:8px;font-size:0;background-color:` + inkColor + `">&nbsp;</td>`)
	}
	if pct < 100 {
		rest := strconv.Itoa(100 - pct)
		d.html.WriteString(`<td width="` + rest + `%" height="8" bgcolor="` + hairColor + `" style="width:` + rest + `%;height:8px;line-height:8px;font-size:0;background-color:` + hairColor + `">&nbsp;</td>`)
	}
	d.html.WriteString(`</tr></tbody></table>`)
	d.html.WriteString(`<table role="presentation" cellpadding="0" cellspacing="0" border="0" width="100%" style="border-collapse:collapse;width:100%"><tbody><tr>` +
		`<td style="padding:8px 0 22px;font-family:` + monoFont + `;font-size:12px;line-height:18px;color:` + dimColor + `">` + esc(left) + `</td>` +
		`<td align="right" style="padding:8px 0 22px;font-family:` + monoFont + `;font-size:12px;line-height:18px;color:` + dimColor + `">` + esc(right) + `</td>` +
		`</tr></tbody></table>`)
}

// rule is the full-width separator inside the card.
func (d *doc) rule() {
	d.text.WriteString("---\n\n")
	d.html.WriteString(`<table role="presentation" cellpadding="0" cellspacing="0" border="0" width="100%" style="border-collapse:collapse"><tbody>` +
		`<tr><td height="28" style="height:28px;line-height:28px;font-size:0">&nbsp;</td></tr>` +
		`<tr><td height="1" bgcolor="` + hairColor + `" style="height:1px;line-height:1px;font-size:0;background-color:` + hairColor + `">&nbsp;</td></tr>` +
		`<tr><td height="20" style="height:20px;line-height:20px;font-size:0">&nbsp;</td></tr></tbody></table>`)
}

// gap is vertical space that survives clients which drop margins.
func (d *doc) gap(px int) {
	h := strconv.Itoa(px)
	d.html.WriteString(`<table role="presentation" cellpadding="0" cellspacing="0" border="0"><tbody><tr><td height="` + h + `" style="height:` + h + `px;line-height:` + h + `px;font-size:0">&nbsp;</td></tr></tbody></table>`)
}

// group writes a count with thousands separators.
func group(n int64) string {
	s := strconv.FormatInt(n, 10)
	if n < 0 {
		return s
	}
	var b strings.Builder
	for i, c := range s {
		if i > 0 && (len(s)-i)%3 == 0 {
			b.WriteByte(',')
		}
		b.WriteRune(c)
	}
	return b.String()
}

// message renders the accumulated blocks into the full email.
func (d *doc) message(to string) Message {
	var h strings.Builder
	h.WriteString(`<!DOCTYPE html PUBLIC "-//W3C//DTD XHTML 1.0 Transitional//EN" "http://www.w3.org/TR/xhtml1/DTD/xhtml1-transitional.dtd">` +
		`<html lang="en" xmlns="http://www.w3.org/1999/xhtml"><head>` +
		`<meta http-equiv="Content-Type" content="text/html; charset=UTF-8" />` +
		`<meta name="viewport" content="width=device-width,initial-scale=1" />` +
		`<meta name="color-scheme" content="light dark" />` +
		`<meta name="supported-color-schemes" content="light dark" />` +
		`<title>` + esc(d.subject) + `</title>` +
		`<!--[if mso]><xml><o:OfficeDocumentSettings><o:PixelsPerInch>96</o:PixelsPerInch></o:OfficeDocumentSettings></xml><![endif]-->` +
		`<style type="text/css">@media only screen and (max-width:620px){.wrap{width:100%!important}.pad{padding-left:24px!important;padding-right:24px!important}}a{color:` + accentHex + `}</style>` +
		`</head><body style="margin:0;padding:0;background-color:` + groundHex + `">`)

	// The preheader is what the inbox list shows next to the subject; it is
	// hidden in the body itself.
	h.WriteString(`<span style="display:none!important;visibility:hidden;opacity:0;color:transparent;height:0;width:0;overflow:hidden;mso-hide:all;font-size:1px;line-height:1px">` + esc(d.preheader) + `</span>`)

	h.WriteString(`<table role="presentation" cellpadding="0" cellspacing="0" border="0" width="100%" style="border-collapse:collapse;background-color:` + groundHex + `"><tbody><tr><td align="center" style="padding:32px 12px">` +
		`<table role="presentation" cellpadding="0" cellspacing="0" border="0" width="600" class="wrap" style="border-collapse:collapse;width:600px;max-width:600px"><tbody>`)

	// Header: the mark and the wordmark, drawn on the pixel grid.
	h.WriteString(`<tr><td class="pad" style="padding:0 40px 18px"><table role="presentation" cellpadding="0" cellspacing="0" border="0" style="border-collapse:collapse"><tbody><tr>` +
		`<td valign="middle" width="33" style="width:33px;padding:0">` + markTable + `</td>` +
		`<td width="12" style="width:12px;font-size:0;line-height:0">&nbsp;</td>` +
		`<td valign="middle" style="padding:0">` + wordTable + `</td>` +
		`</tr></tbody></table></td></tr>`)

	// The card.
	h.WriteString(`<tr><td bgcolor="` + paperColor + `" class="pad" style="background-color:` + paperColor + `;border:1px solid ` + hairColor + `;padding:36px 40px 40px">`)
	if d.eyebrow != "" {
		h.WriteString(`<div style="font-family:` + monoFont + `;font-size:11px;line-height:14px;letter-spacing:1px;text-transform:uppercase;color:` + dimColor + `;padding-bottom:10px">` + esc(d.eyebrow) + `</div>`)
	}
	h.WriteString(`<h1 style="margin:0 0 16px;font-family:` + serifFont + `;font-size:30px;line-height:34px;mso-line-height-rule:exactly;font-weight:normal;color:` + inkColor + `">` + esc(d.title) + `</h1>`)
	h.WriteString(d.html.String())
	h.WriteString(`</td></tr>`)

	// Footer: why this arrived, then the three links.
	h.WriteString(`<tr><td class="pad" style="padding:20px 40px 0;font-family:` + sansFont + `;font-size:12px;line-height:19px;color:` + dimColor + `">` + esc(d.reason) + `</td></tr>`)
	link := func(label, url string) string {
		return `<a href="` + url + `" style="color:` + dimColor + `;text-decoration:underline">` + esc(label) + `</a>`
	}
	h.WriteString(`<tr><td class="pad" style="padding:14px 40px 0;font-family:` + monoFont + `;font-size:11px;line-height:18px;color:` + dimColor + `">` +
		link(d.optOut, appURL+"/settings") + ` &middot; ` + link("Docs", siteURL+"/docs") + ` &middot; ` + link("Status", siteURL+"/status") + `</td></tr>`)
	h.WriteString(`<tr><td height="40" style="height:40px;line-height:40px;font-size:0">&nbsp;</td></tr>`)
	h.WriteString(`</tbody></table></td></tr></tbody></table></body></html>`)

	var t strings.Builder
	if d.eyebrow != "" {
		t.WriteString(strings.ToUpper(d.eyebrow) + "\n")
	}
	t.WriteString(d.title + "\n\n")
	t.WriteString(d.text.String())
	t.WriteString(d.reason + "\n")
	t.WriteString("Exorails — hosted MCP gateway — " + siteURL + "\n")

	return Message{To: to, Subject: d.subject, Text: t.String(), HTML: h.String()}
}

// The public addresses the footer points at. Defaults to Exorails Cloud;
// FromConfig updates them for self-hosted deployments.
var (
	siteURL = "https://exorails.net"
	appURL  = "https://app.exorails.net"
)

// SetPublicURLs overrides the links written into email footers and staff links.
func SetPublicURLs(web, app string) {
	if w := strings.TrimRight(strings.TrimSpace(web), "/"); w != "" {
		siteURL = w
	}
	if a := strings.TrimRight(strings.TrimSpace(app), "/"); a != "" {
		appURL = a
	}
}

// plural returns "1 day" or "3 days".
func plural(n int, unit string) string {
	if n == 1 {
		return fmt.Sprintf("%d %s", n, unit)
	}
	return fmt.Sprintf("%d %ss", n, unit)
}
