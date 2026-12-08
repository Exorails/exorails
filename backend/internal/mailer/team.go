package mailer

import "strconv"

// toolsWhat is "a tool" or "3 tools".
func toolsWhat(tools []string) string {
	if len(tools) > 1 {
		return strconv.Itoa(len(tools)) + " tools"
	}
	return "a tool"
}

// AuthorizerLeft tells an owner or admin that someone who left the
// organization (removed from it, or their account deleted) had authorized
// shared accounts for its gateways that are theirs, or that nothing shows
// are not: those tools stop until an admin authorizes an account again.
// tools names each one ("Google Drive in Payroll"); link opens the
// gateways.
func AuthorizerLeft(to, person string, tools []string, link string) Message {
	what := toolsWhat(tools)
	d := newDoc(person+" left: authorize "+what+" again",
		"The tools "+person+" authorized with an account of theirs are stopped.",
		"Security", what+" to authorize again.",
		"Security notices are always sent and cannot be turned off.")
	d.p(person + " no longer belongs to the organization. These tools used an account of theirs (at one of their addresses, or one whose address is unknown), so calls to them fail until an admin authorizes an account again.")
	rs := make([]row, 0, len(tools))
	for _, s := range tools {
		rs = append(rs, row{Label: "Tool", Value: s})
	}
	d.rows(rs...)
	d.button("Open the gateways", link)
	d.pEnd("A dedicated account keeps a tool running when the person who authorized it leaves: an owner of the organization takes their place.")
	return d.message(to)
}

// AuthorizerTransferred tells an owner that someone who left the
// organization had authorized, for its gateways, accounts that are not
// theirs (a dedicated account, a shared mailbox): those tools keep
// running, and owner, an owner of the organization, is now the person who
// authorized them. tools names each one.
func AuthorizerTransferred(to, person, owner string, tools []string, link string) Message {
	what := toolsWhat(tools)
	d := newDoc(person+" left: "+owner+" now authorizes "+what,
		"The tools "+person+" authorized with accounts that are not theirs keep running.",
		"Security", what+" handed to an owner.",
		"Security notices are always sent and cannot be turned off.")
	d.p(person + " no longer belongs to the organization. They had authorized these tools with accounts that are not theirs, so the tools keep running, and " + owner + ", an owner of the organization, is now the person who authorized them.")
	rs := make([]row, 0, len(tools))
	for _, s := range tools {
		rs = append(rs, row{Label: "Tool", Value: s})
	}
	d.rows(rs...)
	d.button("Open the gateways", link)
	d.pEnd("If one of these accounts should no longer be used, disconnect it, or authorize another account, from its tool.")
	return d.message(to)
}
