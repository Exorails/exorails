package mailer

import (
	"net/url"
	"strconv"
	"strings"
)

// The transactional emails an account receives. Copy stays plain: what
// happened, what it means, what to do. Each one names in its footer why it
// arrived, and security notices say plainly that they cannot be turned off.

func VerifyEmail(to, link string) Message {
	d := newDoc("Confirm your email", "One click and your Exorails account is ready. The link expires in 24 hours.",
		"Confirm", "Confirm your email.", "Sent because an account was created with this address.")
	d.p("One click and your Exorails account is ready. The link expires in 24 hours.")
	d.button("Confirm email", link)
	d.urlBox("Or paste this URL", link)
	d.pEnd("If you did not create an account, ignore this email. Nothing is set up until the link is opened.")
	return d.message(to)
}

func MagicLink(to, link string) Message {
	d := newDoc("Your sign-in link", "The link expires in 15 minutes and can be used once. If this was not you, ignore it.",
		"Sign in", "Your sign-in link.", "Sent because someone asked for a sign-in link for this address.")
	d.p("Use the button below to sign in to Exorails as " + to + ". The link expires in 15 minutes and can be used once.")
	d.button("Sign in to Exorails", link)
	d.urlBox("Or paste this URL", link)
	d.pInk("If you did not ask to sign in,", "ignore this email. The link stops working on its own and nothing changed on your account.")
	return d.message(to)
}

func ResetPassword(to, link string) Message {
	d := newDoc("Reset your password", "Choose a new password. The link expires in 15 minutes and can be used once.",
		"Security", "Reset your password.", "Security notices are always sent and cannot be turned off.")
	d.p("Choose a new password with the link below. It expires in 15 minutes and can be used once.")
	d.button("Choose a new password", link)
	d.urlBox("Or paste this URL", link)
	d.pInk("If you did not ask for this,", "ignore this email. Your current password keeps working and nothing changed on your account.")
	return d.message(to)
}

func Invite(to, orgName, inviter, link string) Message {
	d := newDoc("You are invited to "+orgName+" on Exorails", "You get your own URL for every shared gateway. The invitation expires in seven days.",
		"Team", "Join "+orgName+".", "Sent because an admin of the organization invited this address.")
	d.p(inviter + " invited you to the " + orgName + " organization on Exorails. You get your own URL for every gateway shared with you, so nothing you use is shared with anyone else.")
	d.rows(
		row{Label: "Organization", Value: orgName},
		row{Label: "Invited by", Value: inviter},
		row{Label: "Expires", Value: "in 7 days"},
	)
	d.button("Accept the invitation", link)
	return d.message(to)
}

func FreeExhausted(to, link string) Message {
	d := newDoc("Your Free calls for this month are used up", "Calls answer 429 until the month resets. Nothing is billed on Free.",
		"Usage", "Free ran out for this month.", "Sent when a plan's included calls are used up.")
	d.optOut = "Turn off usage alerts"
	d.p("Your gateways answered every call included in Free this month. Calls now return 429 until the month resets. Nothing is billed.")
	d.p("Upgrading takes effect immediately: gateways, URLs and secrets stay exactly as they are.")
	d.button("See plans", link)
	return d.message(to)
}

func SpendCapReached(to, amount, link string) Message {
	d := newDoc("Spend cap reached", "Calls answer 429 instead of billing past "+amount+".",
		"Billing", "Your spend cap stopped the gateway.", "Sent when the monthly spend cap you set is reached.")
	d.optOut = "Turn off usage alerts"
	d.p("Calls reached the monthly spend cap of " + amount + " you set. The gateway now answers 429 instead of billing more.")
	d.p("Raise the cap or remove it to resume. Nothing else changed: your gateways, URLs and secrets are untouched.")
	d.button("Billing", link)
	return d.message(to)
}

// URLExpiring reminds the holder of a gateway URL that it stops working on
// date (in days days); link opens the gateway.
func URLExpiring(to, envName, date string, days int, link string) Message {
	when := "in " + plural(days, "day")
	if days <= 1 {
		when = "tomorrow"
	}
	d := newDoc("Your Exorails URL for "+envName+" expires on "+date,
		"Open the gateway and a fresh URL is issued automatically.",
		"Security", "Your "+envName+" URL expires "+when+".",
		"Security notices are always sent and cannot be turned off.")
	d.p("The gateway URL you use for " + envName + " expires on " + date + ". After that, calls made with it answer 401.")
	d.rows(
		row{Label: "Gateway", Value: envName},
		row{Label: "Expires on", Value: date},
		row{Label: "Left", Value: when},
	)
	d.button("Open "+envName, link)
	d.pEnd("Opening the gateway issues a fresh URL automatically. Paste it into your agent's configuration, or rotate now if you prefer to pick the moment.")
	return d.message(to)
}

func GrantExpired(to, toolName, envName, link string) Message {
	d := newDoc(toolName+" needs authorization again", "Calls to its tools fail until it is authorized again.",
		"Security", toolName+" needs authorization again.", "Security notices are always sent and cannot be turned off.")
	d.p("The authorization for " + toolName + " could not be refreshed, so calls to its tools fail until you authorize it again. Nothing else in the gateway is affected.")
	d.rows(
		row{Label: "Tool", Value: toolName},
		row{Label: "Gateway", Value: envName},
	)
	d.button("Authorize "+toolName, link)
	return d.message(to)
}

// ConnectionExpired tells a person their own connection of a tool lapsed:
// the gateway calls it with their account only, so only they can renew it.
func ConnectionExpired(to, toolName, envName, link string) Message {
	d := newDoc("Reconnect your "+toolName, envName+" cannot call "+toolName+" for you until you connect it again.",
		"Security", "Your "+toolName+" connection expired.", "Security notices are always sent and cannot be turned off.")
	d.p("Your connection of " + toolName + " could not be refreshed, so calls you make to its tools through " + envName + " fail until you connect it again. Nobody else's access is affected.")
	d.rows(
		row{Label: "Tool", Value: toolName},
		row{Label: "Gateway", Value: envName},
	)
	d.button("Reconnect "+toolName, link)
	return d.message(to)
}

func PaymentFailed(to, link string) Message {
	d := newDoc("Payment failed", "Your gateways keep working while we retry. Update your payment method.",
		"Billing", "We could not charge your card.", "Sent when a payment for your subscription fails.")
	d.p("The last payment for your Exorails subscription failed. Your gateways keep working while we retry over the next few days.")
	d.p("Updating your payment method now avoids any interruption.")
	d.button("Update payment method", link)
	return d.message(to)
}

func LeadReceived(to, name, email, company, volume, message string) Message {
	d := newDoc("New Enterprise lead: "+company, name+" from "+company+" asked to talk.",
		"Sales", "New Enterprise lead.", "Sent to staff when the Enterprise form is submitted.")
	d.p(name + " from " + company + " asked to talk.")
	rows := []row{
		{Label: "Name", Value: name},
		{Label: "Email", Value: email},
		{Label: "Company", Value: company},
	}
	if volume != "" {
		rows = append(rows, row{Label: "People", Value: volume})
	}
	d.rows(rows...)
	// What they wrote decides whether this is worth a reply: a lead that
	// arrives without it costs a trip to the admin to find out.
	if message = strings.TrimSpace(message); message != "" {
		d.label("What they wrote")
		for _, para := range strings.Split(clip(message, 1200), "\n\n") {
			if para = strings.TrimSpace(para); para != "" {
				d.p(para)
			}
		}
	}
	d.button("Reply to "+name, "mailto:"+email+"?subject="+url.QueryEscape("Re: Exorails for "+company))
	d.gap(24)
	d.pEnd("Everything they filled in is in the admin under Support, then Leads.")
	return d.message(to)
}

// clip shortens a quoted message; the whole of it stays in the admin.
func clip(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return strings.TrimSpace(s[:n]) + "…"
}

// SignupReceived tells staff that an account was created. how names the way
// in: "Email and password", or the provider of a social sign-in.
func SignupReceived(to, name, email, how string) Message {
	d := newDoc("New Exorails signup: "+name, name+" created an account with "+email+".",
		"Signups", "A new account.", "Sent to staff when an account is created.")
	d.p(name + " signed up. The account starts on Free with a personal organization and no gateway yet.")
	d.rows(
		row{Label: "Name", Value: name},
		row{Label: "Email", Value: email},
		row{Label: "Signed up with", Value: how},
	)
	d.button("Open in the admin", appURL+"/admin/users")
	return d.message(to)
}

func EnvironmentsSuspended(to, link string) Message {
	d := newDoc("Some gateways are paused", "Gateways beyond the ones included in Free are paused. Nothing is deleted.",
		"Billing", "Gateways beyond Free are paused.", "Sent when a subscription ends and gateways exceed the Free plan.")
	d.p("Your subscription ended, so the gateways beyond the ones included in Free are paused: their URLs answer 403.")
	d.p("Their settings, secrets and tools stay readable for " + strconv.Itoa(30) + " days. Upgrading resumes them instantly, exactly as they were.")
	d.button("Billing", link)
	return d.message(to)
}

// JobFailing tells staff that a background job failed several runs in a
// row.
func JobFailing(to, job, detail string, runs int, link string) Message {
	times := strconv.Itoa(runs) + " runs in a row"
	if runs == 1 {
		times = "its last run"
	}
	d := newDoc("Job failing: "+job, job+" failed "+times+".",
		"System", "A background job keeps failing.", "Sent to staff, at most once every 6 hours per job, while a watched job fails.")
	d.p(job + " failed " + times + ". It runs again on its schedule; this email comes back after 6 hours if it still fails.")
	d.rows(
		row{Label: "Job", Value: job},
		row{Label: "Last error", Value: detail},
	)
	d.button("Open the jobs", link)
	return d.message(to)
}

// ToolApprovalRequested notifies an admin that an agent call is paused waiting
// for human approval.
func ToolApprovalRequested(to, envName, serverAlias, toolName, requester, argsPreview, link string) Message {
	d := newDoc("Approval required: "+toolName, "An agent requested "+toolName+" on "+envName+".",
		"Approvals", "A tool call is waiting for approval.", "Sent to organization admins when a protected MCP tool is invoked.")
	d.p("An agent paused on a tool call that requires human approval before execution.")
	rows := []row{
		{Label: "Gateway", Value: envName},
		{Label: "Tool", Value: serverAlias + " / " + toolName},
	}
	if requester != "" {
		rows = append(rows, row{Label: "Caller", Value: requester})
	}
	if argsPreview != "" {
		rows = append(rows, row{Label: "Arguments", Value: argsPreview})
	}
	d.rows(rows...)
	d.button("Review approval", link)
	return d.message(to)
}
