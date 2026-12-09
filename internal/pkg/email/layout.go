package email

import (
	"html"
	"os"
	"strings"
)

// Brand colours, shared with the dashboard.
const (
	brandBlue  = "#2563EB"
	brandNavy  = "#0A1020"
	textInk    = "#0F172A"
	textBody   = "#334155"
	textMuted  = "#64748B"
	lineColour = "#E2E8F0"
	pageColour = "#EEF2F7"
	fontStack  = "Inter,'Helvetica Neue',Helvetica,Arial,sans-serif"
)

func frontendBase() string {
	base := strings.TrimRight(strings.TrimSpace(os.Getenv("FRONTEND_URL")), "/")
	if base == "" {
		base = "https://ogaos.com"
	}
	return base
}

// Intro is the top of a message body: an optional small blue label above a
// large headline, as in the OgaOS email design.
func Intro(label, title string) string {
	var b strings.Builder
	if strings.TrimSpace(label) != "" {
		b.WriteString(`<p class="label" style="margin:0 0 10px;font:700 13px/1.4 ` + fontStack + `;letter-spacing:0.06em;text-transform:uppercase;color:` + brandBlue + `">` + html.EscapeString(label) + `</p>`)
	}
	b.WriteString(`<h1 style="margin:0 0 20px;font:800 30px/1.2 ` + fontStack + `;letter-spacing:-0.02em;color:` + textInk + `">` + html.EscapeString(title) + `</h1>`)
	return b.String()
}

// Button is a call-to-action that works in every mail app. url must already
// be checked (https or the OgaOS site).
func Button(label, url string) string {
	if strings.TrimSpace(label) == "" || strings.TrimSpace(url) == "" {
		return ""
	}
	return `<table role="presentation" class="btn" cellpadding="0" cellspacing="0" border="0" style="margin:28px 0 8px"><tr><td style="border-radius:10px;background:` + brandBlue + `"><a href="` + html.EscapeString(url) + `" style="display:inline-block;padding:15px 30px;font:700 15px/1 ` + fontStack + `;color:#ffffff;text-decoration:none;border-radius:10px">` + html.EscapeString(label) + `</a></td></tr></table>`
}

func footerNote(s Sender) string {
	switch s {
	case Support:
		return "Questions? Reply to this email and the OgaOS support team will help."
	case Customer:
		return "You are receiving this email because you have an OgaOS account."
	default:
		return "This is an automatic message, so replies to this address are not read. For help, write to support@ogaos.com."
	}
}

// Layout wraps a message body in the OgaOS email design: a dark header with
// the logo, a white card, and a footer. On phones the card fills the screen
// and buttons go full width.
func Layout(subject, body string, sender Sender) string {
	lower := strings.ToLower(body)
	if i := strings.Index(lower, "<body"); i >= 0 {
		if j := strings.Index(lower[i:], ">"); j >= 0 {
			body = body[i+j+1:]
			if k := strings.Index(strings.ToLower(body), "</body>"); k >= 0 {
				body = body[:k]
			}
		}
	}
	base := frontendBase()
	link := func(path, text string) string {
		return `<a href="` + html.EscapeString(base+path) + `" style="color:` + textMuted + `;text-decoration:underline">` + text + `</a>`
	}
	var b strings.Builder
	b.WriteString(`<!doctype html><html lang="en"><head><meta charset="utf-8"><meta name="viewport" content="width=device-width,initial-scale=1"><meta name="color-scheme" content="light only"><meta name="supported-color-schemes" content="light"><title>`)
	b.WriteString(html.EscapeString(subject))
	b.WriteString(`</title><style>
body{margin:0;padding:0;-webkit-text-size-adjust:100%}
.content h1{margin:0 0 20px;font:800 30px/1.2 ` + fontStack + `;letter-spacing:-0.02em;color:` + textInk + `}
.content h2{margin:28px 0 12px;font:700 20px/1.3 ` + fontStack + `;color:` + textInk + `}
.content p{margin:0 0 16px}
.content blockquote{margin:0 0 16px;padding:16px 20px;border-radius:12px;background:#EFF6FF;border:1px solid #BFDBFE;color:` + textInk + `}
.content a{color:` + brandBlue + `}
.content ul{margin:0 0 16px;padding-left:22px}
.content table{max-width:100%}
@media (max-width:620px){
.outer{padding:0!important}
.card{border-radius:0!important;width:100%!important}
.head{padding:20px 24px!important}
.content{padding:28px 24px 32px!important}
.content h1{font-size:26px!important}
.btn,.btn td{width:100%!important}
.btn a{display:block!important;text-align:center!important}
.foot{padding:24px 24px 32px!important}
}
</style></head><body style="margin:0;padding:0;background:` + pageColour + `">`)
	// Inbox preview line.
	b.WriteString(`<div style="display:none;max-height:0;overflow:hidden;opacity:0;color:transparent">` + html.EscapeString(subject) + `</div>`)
	b.WriteString(`<table role="presentation" width="100%" cellpadding="0" cellspacing="0" border="0" style="background:` + pageColour + `"><tr><td class="outer" align="center" style="padding:40px 12px">`)
	b.WriteString(`<table role="presentation" class="card" width="600" cellpadding="0" cellspacing="0" border="0" style="width:600px;max-width:600px;background:#ffffff;border-radius:16px;overflow:hidden">`)
	// Header
	b.WriteString(`<tr><td class="head" style="background:` + brandNavy + `;padding:24px 40px"><table role="presentation" cellpadding="0" cellspacing="0" border="0"><tr>` +
		`<td width="34" height="34" align="center" style="width:34px;height:34px;border-radius:9px;background:` + brandBlue + `;font:800 18px/34px ` + fontStack + `;color:#ffffff">O</td>` +
		`<td style="padding-left:10px;font:800 20px/1 ` + fontStack + `;color:#ffffff;letter-spacing:-0.01em">OgaOS</td></tr></table></td></tr>`)
	// Body
	b.WriteString(`<tr><td class="content" style="padding:40px 40px 36px;font:16px/1.65 ` + fontStack + `;color:` + textBody + `">`)
	b.WriteString(body)
	b.WriteString(`</td></tr></table>`)
	// Footer
	b.WriteString(`<table role="presentation" class="card" width="600" cellpadding="0" cellspacing="0" border="0" style="width:600px;max-width:600px"><tr><td class="foot" align="center" style="padding:28px 40px 36px;font:12px/1.7 ` + fontStack + `;color:` + textMuted + `">`)
	b.WriteString(`<p style="margin:0 0 10px">` + html.EscapeString(footerNote(sender)) + `</p>`)
	b.WriteString(`<p style="margin:0 0 10px">` + link("/support", "Help centre") + ` &nbsp;·&nbsp; ` + link("/privacy", "Privacy policy") + ` &nbsp;·&nbsp; ` + link("", "ogaos.com") + `</p>`)
	social := func(url, name string) string {
		return `<a href="` + url + `" style="color:` + textMuted + `;text-decoration:underline">` + name + `</a>`
	}
	b.WriteString(`<p style="margin:0 0 10px">Follow @ogaoshq on ` +
		social("https://www.instagram.com/ogaoshq/", "Instagram") + `, ` +
		social("https://www.tiktok.com/@ogaoshq", "TikTok") + `, ` +
		social("https://x.com/ogaoshq", "X") + `, ` +
		social("https://www.facebook.com/ogaoshq", "Facebook") + ` and ` +
		social("https://www.youtube.com/@ogaoshq", "YouTube") + `</p>`)
	b.WriteString(`<p style="margin:0">OgaOS by Taski Global Services Limited · Lagos, Nigeria</p>`)
	b.WriteString(`</td></tr></table></td></tr></table></body></html>`)
	return b.String()
}

// SiteURL is a full link to a page on the OgaOS site, such as "/dashboard".
func SiteURL(path string) string {
	return frontendBase() + path
}
