package connectors

// SocialTypes are the connectors on the customer's own LinkedIn, Meta and
// X developer apps. They expose every tool (no read-only mode) and create
// ads paused, activated only with the daily budget the customer states;
// the API lists them per SOCIAL_CONNECTORS while they are tried.
var SocialTypes = map[string]bool{
	"linkedin": true, "linkedin_ads": true,
	"facebook": true, "instagram": true, "meta_ads": true,
	"x": true, "x_ads": true,
}
