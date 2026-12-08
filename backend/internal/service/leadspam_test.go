package service

import "testing"

func TestLeadSpamScore(t *testing.T) {
	// The real cold pitch that reached the sales inbox on 2026-09-21.
	spam := `Hi,

We checked your website and noticed that its visibility on Google and Bing appears to be lower than it should be. It looks like some important SEO (Search Engine Optimization) steps may still be incomplete.

This could mean potential customers searching for your services are finding your competitors instead of you.

If you'd like, I can quickly explain what we found and how it can be fixed. Just reply with your phone number and a convenient time to call.

Thanks,
Daniel Edwards`
	is, score, reasons := LeadIsSpam("Daniel Edwards", "daniel.websolution011@gmail.com", "Digital Marketing Agency", spam)
	if !is {
		t.Fatalf("the SEO pitch must be filed as spam, scored %d %v", score, reasons)
	}
	if len(reasons) == 0 {
		t.Fatal("the admin needs to be told why")
	}

	for _, c := range []struct {
		name, email, company, message string
	}{
		{"Mara Lindqvist", "mara@acme.dev", "Acme", "We run support for twelve brands and want one assistant per brand, reading Zendesk and the shared Drive. What does pricing look like above 200 people?"},
		{"Ola Berg", "ola@bergs.no", "Bergs Logistikk", "Hei! Can the assistant answer from our Outlook and SharePoint? We are 80 people and would need SSO."},
		{"Iris Kern", "iris@kern.io", "Kern", ""},
		// A real agency asking for the product, not selling one.
		{"Luc Meyer", "luc@atelier.fr", "Atelier — Digital Marketing Agency", "We are a digital marketing agency of 40 people and want Exorails for our team, over Drive and Notion. Is there a trial?"},
	} {
		if is, score, reasons := LeadIsSpam(c.name, c.email, c.company, c.message); is {
			t.Fatalf("%s is a real lead, scored %d %v", c.name, score, reasons)
		}
	}
}
