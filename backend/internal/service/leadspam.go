package service

import (
	"regexp"
	"strings"
)

// Cold outreach finds every contact form eventually: someone selling SEO,
// web design or leads, writing to us rather than asking about the product.
// Scoring it at the door keeps the sales inbox worth opening. Nothing is
// thrown away: a lead that scores high is filed as spam and stays in the
// admin, where it can be put back.

// LeadSpamThreshold is the score at which a lead is filed as spam.
const LeadSpamThreshold = 4

// pitches are the phrases of an unsolicited offer. Each one found adds its
// weight once, whatever the number of repetitions.
var pitches = []struct {
	phrase string
	weight int
	reason string
}{
	{"your website", 2, "talks about our website"},
	{"your site", 2, "talks about our site"},
	{"we checked", 2, "audited us uninvited"},
	{"we noticed", 2, "audited us uninvited"},
	{"we came across", 2, "audited us uninvited"},
	{"i came across", 2, "audited us uninvited"},
	{"visibility on google", 3, "sells search ranking"},
	{"search engine optimization", 3, "sells search ranking"},
	{"seo", 2, "sells search ranking"},
	{"backlink", 3, "sells links"},
	{"link building", 3, "sells links"},
	{"guest post", 3, "sells links"},
	{"rank higher", 3, "sells search ranking"},
	{"first page of google", 3, "sells search ranking"},
	{"increase traffic", 2, "sells traffic"},
	{"more traffic", 2, "sells traffic"},
	{"web design", 2, "sells web design"},
	{"website redesign", 2, "sells web design"},
	{"mobile app development", 2, "sells development"},
	{"our team of developers", 2, "sells development"},
	{"we specialize in", 2, "sells a service"},
	{"we provide", 1, "sells a service"},
	{"affordable price", 2, "sells a service"},
	{"free audit", 3, "sells an audit"},
	{"free consultation", 2, "sells a call"},
	{"no obligation", 2, "sells a call"},
	{"reply with your phone", 3, "asks for our phone number"},
	{"share your phone", 3, "asks for our phone number"},
	{"convenient time to call", 3, "asks for a call slot"},
	{"good time to call", 3, "asks for a call slot"},
	{"schedule a call", 1, "asks for a call slot"},
	{"hope this email finds you", 2, "template opening"},
	{"hope you are doing well", 2, "template opening"},
	{"quick question", 1, "template opening"},
	{"investment opportunity", 3, "financial pitch"},
	{"bitcoin", 3, "financial pitch"},
	{"crypto", 2, "financial pitch"},
	{"loan", 2, "financial pitch"},
	{"lead generation", 2, "sells leads"},
	{"qualified leads", 2, "sells leads"},
}

// interest are the words of someone asking about Exorails. One of them is
// enough to forgive a company name that reads like an agency.
var interest = []string{
	"exorails", "assistant", "mcp", "gateway", "connector", "pricing", "demo", "trial",
	"self-host", "self host", "on-premise", "on premise", "our employees", "our team needs",
	"per seat", "sso", "saml", "gdpr", "residency", "roadmap", "poc", "pilot",
}

// agencyName matches a company field that is a service rather than a name.
var agencyName = regexp.MustCompile(`(?i)\b(seo|digital marketing|web design|web development|link ?building|lead gen)\b`)

var linkRe = regexp.MustCompile(`https?://`)

// LeadSpamScore rates an Enterprise form submission. The reasons are for
// the admin screen, so they read as statements about the sender.
func LeadSpamScore(name, email, company, message string) (int, []string) {
	text := strings.ToLower(name + " " + email + " " + company + " " + message)
	body := strings.ToLower(message)
	score := 0
	seen := map[string]bool{}
	var reasons []string
	add := func(w int, reason string) {
		score += w
		if !seen[reason] {
			seen[reason] = true
			reasons = append(reasons, reason)
		}
	}
	for _, p := range pitches {
		if strings.Contains(text, p.phrase) {
			add(p.weight, p.reason)
		}
	}
	if agencyName.MatchString(company) {
		add(2, "the company is an agency selling that service")
	}
	if linkRe.MatchString(message) {
		add(1, "links in the message")
	}
	if strings.Count(message, "!") >= 3 {
		add(1, "shouts")
	}
	// Someone asking about Exorails writes about their own company and ours;
	// that outweighs a name that happens to read like an agency.
	for _, w := range interest {
		if strings.Contains(body, w) {
			score -= 3
			reasons = append(reasons, "mentions what they want from us")
			break
		}
	}
	if score < 0 {
		score = 0
	}
	return score, reasons
}

// LeadIsSpam reports whether a submission should be filed away.
func LeadIsSpam(name, email, company, message string) (bool, int, []string) {
	score, reasons := LeadSpamScore(name, email, company, message)
	return score >= LeadSpamThreshold, score, reasons
}
