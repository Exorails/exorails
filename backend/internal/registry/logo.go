package registry

import (
	"bytes"
	"context"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"time"

	"github.com/Exorails/exorails/backend/internal/netguard"
)

// MaxLogoBytes bounds what we store per entry.
const MaxLogoBytes = 128 << 10

// LogoSources describes where a logo may come from, in order of preference.
type LogoSources struct {
	IconURL       string // advertised by the registry
	WebsiteURL    string
	RemoteURL     string // the MCP endpoint
	RepositoryURL string
	RegistryName  string // io.github.<owner>/… gives the GitHub avatar
	// SkipSites avoids the website and endpoint fetches (server known to be
	// down): only the advertised icon and the GitHub avatar are tried.
	SkipSites bool
}

var (
	linkTagRe = regexp.MustCompile(`(?is)<link\b[^>]*>`)
	attrRe    = regexp.MustCompile(`(?is)\b(rel|href|sizes)\s*=\s*(?:"([^"]*)"|'([^']*)'|([^\s"'>]+))`)
)

// FindLogo tries every source and returns the first image that loads. The
// second value is the content type; both are empty when nothing was found.
func FindLogo(ctx context.Context, g *netguard.Guard, src LogoSources) ([]byte, string) {
	// Short per-request timeout and a bounded overall budget: a batch must
	// not stall on a few dead websites.
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	c := &http.Client{Transport: g.Transport(), CheckRedirect: g.CheckRedirect, Timeout: 6 * time.Second}
	try := func(u string) ([]byte, string) {
		if u == "" || ctx.Err() != nil {
			return nil, ""
		}
		if _, err := g.ValidateURL(u); err != nil {
			return nil, ""
		}
		return fetchImage(ctx, c, u)
	}
	if b, t := try(src.IconURL); b != nil {
		return b, t
	}
	if !src.SkipSites {
		sites := []string{}
		if src.WebsiteURL != "" {
			sites = append(sites, src.WebsiteURL)
		}
		// mcp.linear.app → https://linear.app: the brand site usually sits
		// on the apex of the endpoint host.
		if apex := apexSite(src.RemoteURL); apex != "" && apex != originOf(src.WebsiteURL) {
			sites = append(sites, apex)
		}
		for _, site := range sites {
			for _, u := range pageIcons(ctx, c, g, site) {
				if b, t := try(u); b != nil {
					return b, t
				}
			}
			if b, t := try(originOf(site) + "/favicon.ico"); b != nil {
				return b, t
			}
		}
		if b, t := try(originOf(src.RemoteURL) + "/favicon.ico"); b != nil {
			return b, t
		}
	}
	if owner := githubOwner(src.RepositoryURL, src.RegistryName); owner != "" {
		if b, t := try("https://github.com/" + owner + ".png?size=96"); b != nil {
			return b, t
		}
	}
	return nil, ""
}

// pageIcons reads the <link rel=icon> candidates of an HTML page, larger
// and touch icons first.
func pageIcons(ctx context.Context, c *http.Client, g *netguard.Guard, pageURL string) []string {
	if _, err := g.ValidateURL(pageURL); err != nil {
		return nil
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, pageURL, nil)
	if err != nil {
		return nil
	}
	req.Header.Set("Accept", "text/html")
	req.Header.Set("User-Agent", "Mozilla/5.0 (compatible; Exorails-Catalog/1; +https://exorails.net)")
	res, err := c.Do(req)
	if err != nil {
		return nil
	}
	defer res.Body.Close()
	if res.StatusCode != 200 || !strings.Contains(res.Header.Get("Content-Type"), "html") {
		return nil
	}
	body, _ := io.ReadAll(io.LimitReader(res.Body, 512<<10))
	base := res.Request.URL // after redirects
	type cand struct {
		href  string
		score int
	}
	var out []cand
	for _, tag := range linkTagRe.FindAll(body, 200) {
		rel, href, sizes := "", "", ""
		for _, m := range attrRe.FindAllSubmatch(tag, -1) {
			v := string(m[2]) + string(m[3]) + string(m[4])
			switch strings.ToLower(string(m[1])) {
			case "rel":
				rel = strings.ToLower(v)
			case "href":
				href = strings.TrimSpace(v)
			case "sizes":
				sizes = strings.ToLower(v)
			}
		}
		if href == "" || !strings.Contains(rel, "icon") || strings.Contains(rel, "mask-icon") {
			continue
		}
		abs, err := base.Parse(href)
		if err != nil || abs.Scheme != "https" {
			continue
		}
		score := 1
		if strings.Contains(rel, "apple-touch") {
			score = 3
		}
		if strings.Contains(sizes, "192") || strings.Contains(sizes, "180") || strings.Contains(sizes, "any") {
			score += 2
		} else if strings.Contains(sizes, "96") || strings.Contains(sizes, "64") || strings.Contains(sizes, "48") {
			score++
		}
		if strings.HasSuffix(strings.ToLower(abs.Path), ".svg") {
			score++
		}
		out = append(out, cand{href: abs.String(), score: score})
	}
	// Stable selection: best score first, keep at most 4 candidates.
	var urls []string
	for len(out) > 0 && len(urls) < 4 {
		bi := 0
		for i := range out {
			if out[i].score > out[bi].score {
				bi = i
			}
		}
		urls = append(urls, out[bi].href)
		out = append(out[:bi], out[bi+1:]...)
	}
	return urls
}

// fetchImage downloads an image, sniffing the type; nil when it is not an
// image we serve.
func fetchImage(ctx context.Context, c *http.Client, u string) ([]byte, string) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return nil, ""
	}
	req.Header.Set("Accept", "image/png,image/svg+xml,image/webp,image/jpeg,image/*;q=0.8,*/*;q=0.5")
	req.Header.Set("User-Agent", "Mozilla/5.0 (compatible; Exorails-Catalog/1; +https://exorails.net)")
	res, err := c.Do(req)
	if err != nil {
		return nil, ""
	}
	defer res.Body.Close()
	if res.StatusCode != 200 {
		return nil, ""
	}
	body, err := io.ReadAll(io.LimitReader(res.Body, MaxLogoBytes+1))
	if err != nil || len(body) < 64 || len(body) > MaxLogoBytes {
		return nil, ""
	}
	ctype := ImageType(body, res.Header.Get("Content-Type"))
	if ctype == "" {
		return nil, ""
	}
	return body, ctype
}

// ImageType returns the content type we accept for logo bytes, or "".
func ImageType(body []byte, declared string) string {
	switch sniff := http.DetectContentType(body); sniff {
	case "image/png", "image/jpeg", "image/gif", "image/webp", "image/x-icon", "image/vnd.microsoft.icon":
		return sniff
	}
	head := bytes.TrimSpace(body)
	if len(head) > 512 {
		head = head[:512]
	}
	lower := bytes.ToLower(head)
	if bytes.Contains(lower, []byte("<svg")) && (strings.Contains(declared, "svg") || bytes.HasPrefix(lower, []byte("<svg")) || bytes.HasPrefix(lower, []byte("<?xml"))) {
		if bytes.Contains(bytes.ToLower(body), []byte("<script")) {
			return "" // never store scripted SVG
		}
		return "image/svg+xml"
	}
	// Some CDNs serve icons as octet-stream: trust a declared image type when
	// sniffing found nothing, but only for raster formats we can bound.
	if strings.HasPrefix(declared, "image/x-icon") || strings.HasPrefix(declared, "image/vnd.microsoft.icon") {
		return "image/x-icon"
	}
	return ""
}

// apexSite guesses the brand website from an endpoint host by dropping a
// leading service label (mcp., api., app.…) when a registrable domain
// remains: mcp.linear.app → https://linear.app. Bare domains and hosts
// under shared platforms (workers.dev, vercel.app…) yield "".
func apexSite(raw string) string {
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" {
		return ""
	}
	host := strings.ToLower(u.Hostname())
	parts := strings.Split(host, ".")
	if len(parts) < 2 {
		return ""
	}
	if len(parts) == 2 {
		return "https://" + host // the endpoint sits on the brand's apex
	}
	switch parts[0] {
	case "mcp", "api", "app", "www", "remote", "server", "connect", "ai", "agent", "agents", "tools", "hub", "cloud", "docs", "integrations", "developer", "developers":
	default:
		return ""
	}
	rest := strings.Join(parts[1:], ".")
	for _, platform := range []string{"workers.dev", "vercel.app", "netlify.app", "herokuapp.com", "onrender.com", "fly.dev", "railway.app", "up.railway.app", "azurewebsites.net", "cloudfunctions.net", "run.app", "amazonaws.com", "smithery.ai", "glama.ai", "pages.dev", "github.io", "modal.run", "replit.app", "repl.co", "koyeb.app", "ngrok.app", "ngrok.io", "ngrok-free.app", "supabase.co", "hf.space"} {
		if rest == platform || strings.HasSuffix(rest, "."+platform) {
			return ""
		}
	}
	return "https://" + rest
}

func originOf(raw string) string {
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" {
		return ""
	}
	return "https://" + u.Host
}

func githubOwner(repoURL, registryName string) string {
	if u, err := url.Parse(repoURL); err == nil && strings.EqualFold(u.Host, "github.com") {
		parts := strings.Split(strings.Trim(u.Path, "/"), "/")
		if len(parts) >= 1 && parts[0] != "" {
			return parts[0]
		}
	}
	if strings.HasPrefix(registryName, "io.github.") {
		rest := strings.TrimPrefix(registryName, "io.github.")
		if i := strings.Index(rest, "/"); i > 0 {
			return rest[:i]
		}
	}
	return ""
}
