package worker

import (
	"context"
	"strings"
	"sync"
	"time"

	"github.com/Exorails/exorails/backend/internal/model"
	"github.com/Exorails/exorails/backend/internal/oauthclient"
	"github.com/Exorails/exorails/backend/internal/registry"
	"github.com/Exorails/exorails/backend/internal/store"
	"github.com/Exorails/exorails/backend/internal/upstream"
)

// registrySync imports every remote server of the official MCP Registry
// (latest versions) into the catalogue, then deactivates entries the
// registry no longer lists.
func (w *Worker) registrySync(ctx context.Context) (any, error) {
	start := time.Now()
	cl := registry.NewClient(w.svc.Guard)
	batch := make([]store.RegistryEntry, 0, 200)
	inserted, updated, linked, skipped := 0, 0, 0, 0
	flush := func() error {
		if len(batch) == 0 {
			return nil
		}
		i, u, l, err := w.st.UpsertRegistryEntries(ctx, batch, start)
		inserted, updated, linked = inserted+i, updated+u, linked+l
		batch = batch[:0]
		return err
	}
	seen, complete, err := cl.Each(ctx, time.Time{}, func(e registry.Entry) error {
		re, ok := registry.Map(e)
		if !ok {
			skipped++
			return nil
		}
		if _, err := w.svc.Guard.ValidateURL(re.URL); err != nil {
			skipped++
			return nil
		}
		batch = append(batch, *re)
		if len(batch) >= 200 {
			return flush()
		}
		return nil
	})
	if ferr := flush(); ferr != nil && err == nil {
		err = ferr
	}
	stats := map[string]any{"seen": seen, "inserted": inserted, "updated": updated, "linked": linked, "skipped": skipped, "complete": complete, "ms": time.Since(start).Milliseconds()}
	if err != nil {
		return stats, err
	}
	if complete && seen > 1000 {
		gone, _ := w.st.MarkRegistryUnseen(ctx, start)
		stats["deactivated"] = gone
	}
	return stats, nil
}

// registryProbe checks a batch of registry servers: reachable, needs a
// credential, or down; for servers asking for authorization it discovers
// whether OAuth (and dynamic registration) is available.
func (w *Worker) registryProbe(ctx context.Context) (any, error) {
	list, err := w.st.CatalogDueForProbe(ctx, 7*24*time.Hour, 500)
	if err != nil {
		return nil, err
	}
	counts := map[string]int{}
	var mu sync.Mutex
	w.parallel(ctx, len(list), 16, func(i int) {
		e := list[i]
		res := w.probeCatalogEntry(ctx, e)
		if err := w.st.SetCatalogProbe(ctx, e.ID, res); err != nil {
			return
		}
		mu.Lock()
		counts[res.Status]++
		mu.Unlock()
	})
	return map[string]any{"probed": len(list), "statuses": counts}, nil
}

func (w *Worker) probeCatalogEntry(ctx context.Context, e model.CatalogEntry) store.CatalogProbeResult {
	pctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	tools, status, reason := w.svc.Dialer.Probe(pctx, upstream.Spec{URL: e.URL, Transport: e.Transport, Timeout: 12 * time.Second})
	switch status {
	case model.ToolStatusOK:
		mode := ""
		if e.AuthMode == "oauth" || e.AuthMode == "" {
			mode = "none" // it answered without a credential
		}
		return store.CatalogProbeResult{Status: "ok", Tools: len(tools), AuthMode: mode, Reason: upstream.CredentialHint(tools)}
	case model.ToolStatusNeedsAuth:
		res := store.CatalogProbeResult{Status: "auth", Reason: reason}
		dctx, dcancel := context.WithTimeout(ctx, 12*time.Second)
		defer dcancel()
		if _, meta, err := oauthclient.Discover(dctx, w.svc.Guard, e.URL); err == nil && meta != nil {
			dcr := meta.SupportsDCR() || meta.ClientIDMetadataDocSupported
			res.AuthMode, res.Issuer, res.DCR = "oauth", meta.Issuer, &dcr
		} else if e.AuthMode == "none" || e.AuthMode == "" {
			res.AuthMode = "token"
		}
		return res
	default:
		st := "unreachable"
		if strings.Contains(strings.ToLower(reason), "timeout") || strings.Contains(strings.ToLower(reason), "deadline") {
			st = "error"
		}
		return store.CatalogProbeResult{Status: st, Reason: reason}
	}
}

// registryLogos fetches logos for entries that have none: the registry
// icon, the website favicon, the endpoint favicon, the GitHub avatar.
func (w *Worker) registryLogos(ctx context.Context) (any, error) {
	list, err := w.st.CatalogDueForLogo(ctx, 30*24*time.Hour, 400)
	if err != nil {
		return nil, err
	}
	found := 0
	var mu sync.Mutex
	w.parallel(ctx, len(list), 16, func(i int) {
		e := list[i]
		down := e.ProbeStatus != nil && (*e.ProbeStatus == "unreachable" || *e.ProbeStatus == "error")
		src := registry.LogoSources{IconURL: deref(e.IconURL), WebsiteURL: deref(e.WebsiteURL), RemoteURL: e.URL, RepositoryURL: deref(e.RepositoryURL), RegistryName: deref(e.RegistryName), SkipSites: down && deref(e.WebsiteURL) == ""}
		if src.WebsiteURL == "" && src.IconURL == "" {
			src.WebsiteURL = deref(e.DocsURL)
		}
		data, ctype := registry.FindLogo(ctx, w.svc.Guard, src)
		if err := w.st.SetCatalogLogo(ctx, e.ID, data, ctype); err != nil {
			return
		}
		if data != nil {
			mu.Lock()
			found++
			mu.Unlock()
		}
	})
	return map[string]any{"tried": len(list), "found": found}, nil
}

// registryStars refreshes the GitHub star count of catalogue entries whose
// repository is on github.com, so the dashboard can rank by popularity. With
// a GITHUB_API_TOKEN it batches through GraphQL (500 entries per run); without
// one it uses the unauthenticated REST API (60/h), so the batch is small and
// stops on a rate limit. Entries whose repo is gone are stamped (stars nil)
// and not retried before the weekly refresh window.
func (w *Worker) registryStars(ctx context.Context) (any, error) {
	token := w.cfg.GitHubAPIToken
	batch := 500
	if token == "" {
		batch = 10
	}
	list, err := w.st.CatalogDueForStars(ctx, 7*24*time.Hour, batch)
	if err != nil {
		return nil, err
	}
	targets := make([]registry.StarTarget, 0, len(list))
	for _, e := range list {
		targets = append(targets, registry.StarTarget{ID: e.ID, RepoURL: deref(e.RepositoryURL)})
	}
	counts, rateLimited := registry.FetchStars(ctx, w.svc.Guard, token, targets)
	fetched := 0
	for id, stars := range counts {
		if err := w.st.SetCatalogStars(ctx, id, stars); err != nil {
			continue
		}
		fetched++
	}
	return map[string]any{"tried": len(targets), "fetched": fetched, "rateLimited": rateLimited, "authenticated": token != ""}, nil
}

// parallel runs fn(i) for i in [0,n) with bounded concurrency.
func (w *Worker) parallel(ctx context.Context, n, workers int, fn func(i int)) {
	if n == 0 {
		return
	}
	if workers > n {
		workers = n
	}
	idx := make(chan int)
	var wg sync.WaitGroup
	for k := 0; k < workers; k++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := range idx {
				if ctx.Err() != nil {
					return
				}
				fn(i)
			}
		}()
	}
	for i := 0; i < n; i++ {
		if ctx.Err() != nil {
			break
		}
		idx <- i
	}
	close(idx)
	wg.Wait()
}

func deref(s *string) string {
	if s == nil {
		return ""
	}
	return *s
}
