package connectors

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/Exorails/exorails/backend/internal/model"
)

func init() { register(kubernetesConnector{}) }

// kubernetesConnector talks to the Kubernetes API with a bearer token
// (typically a service-account token).
type kubernetesConnector struct{}

func (kubernetesConnector) Spec() Spec {
	return Spec{
		Type: "kubernetes", Name: "Kubernetes", SecretKind: "credentials",
		Description: "List and inspect namespaces, pods, deployments and services, read pod logs, and (optionally) scale or restart. Paste a service-account token; the gateway calls the API server for you.",
		SecretLabel: "Bearer token", SecretHint: "eyJhbGciOi… (service-account token; read-only RBAC recommended)",
		Fields: []Field{
			{Key: "apiServer", Label: "API server URL", Type: "text", Placeholder: "https://k8s.example.com:6443", Required: true},
			{Key: "namespace", Label: "Default namespace", Type: "text", Default: "default"},
			{Key: "caCert", Label: "Cluster CA certificate (PEM)", Type: "textarea", Hint: "Optional. Leave empty for a publicly trusted certificate."},
			{Key: "readOnly", Label: "Read-only", Type: "boolean", Default: true, Hint: "Turn off to expose scale, restart and delete_pod."},
			{Key: "maxItems", Label: "Item limit", Type: "number", Default: 100, Hint: "Objects per list (max 500)."},
		},
		Docs: "/docs/connectors#kubernetes",
	}
}

func (kubernetesConnector) Validate(cfg Config) (Config, error) {
	api := strings.TrimRight(cfg.str("apiServer", ""), "/")
	if api == "" {
		return nil, errors.New("apiServer is required")
	}
	if !hasHTTPScheme(api) {
		return nil, errors.New("apiServer must be an https URL")
	}
	ca := strings.TrimSpace(cfg.str("caCert", ""))
	if ca != "" && !strings.Contains(ca, "BEGIN CERTIFICATE") {
		return nil, errors.New("caCert must be a PEM certificate")
	}
	return Config{
		"apiServer": api, "namespace": cfg.str("namespace", "default"), "caCert": ca,
		"readOnly": cfg.ReadOnly(), "maxItems": cfg.integer("maxItems", 100, 1, 500),
	}, nil
}

func (kubernetesConnector) Tools(cfg Config) []model.ToolSnapshot {
	ro := cfg.ReadOnly()
	nsProp := `"namespace":{"type":"string","description":"Defaults to the connector's namespace"}`
	tools := []model.ToolSnapshot{
		tool("namespaces", "List namespaces", "List namespaces with their status.", `{"type":"object","properties":{}}`, true, false),
		tool("pods", "List pods", "List pods in a namespace with phase, restarts, node and age. Optional label selector.", `{"type":"object","properties":{`+nsProp+`,"selector":{"type":"string","description":"Label selector, e.g. app=web"}}}`, true, false),
		tool("deployments", "List deployments", "List deployments with ready/desired replicas and images.", `{"type":"object","properties":{`+nsProp+`}}`, true, false),
		tool("services", "List services", "List services with type, cluster IP and ports.", `{"type":"object","properties":{`+nsProp+`}}`, true, false),
		tool("logs", "Pod logs", "Return the last lines of a pod's logs (optional container, default tail 200 lines).", `{"type":"object","properties":{"pod":{"type":"string"},`+nsProp+`,"container":{"type":"string"},"tail":{"type":"integer"},"previous":{"type":"boolean"}},"required":["pod"]}`, true, false),
		tool("describe", "Get an object", "Return the full JSON of one object: kind pod, deployment, service, configmap, node, ingress, job, cronjob, statefulset, daemonset, namespace.", `{"type":"object","properties":{"kind":{"type":"string"},"name":{"type":"string"},`+nsProp+`},"required":["kind","name"]}`, true, false),
		tool("events", "Recent events", "Warning and normal events of a namespace, newest first.", `{"type":"object","properties":{`+nsProp+`}}`, true, false),
	}
	if !ro {
		tools = append(tools,
			tool("scale", "Scale a deployment", "Set the replica count of a deployment.", `{"type":"object","properties":{"deployment":{"type":"string"},"replicas":{"type":"integer"},`+nsProp+`},"required":["deployment","replicas"]}`, false, true),
			tool("restart", "Restart a deployment", "Rolling restart (patches the pod template annotation).", `{"type":"object","properties":{"deployment":{"type":"string"},`+nsProp+`},"required":["deployment"]}`, false, true),
			tool("delete_pod", "Delete a pod", "Delete one pod (its controller recreates it). Irreversible for bare pods.", `{"type":"object","properties":{"pod":{"type":"string"},`+nsProp+`},"required":["pod"]}`, false, true),
		)
	}
	return tools
}

type k8sSession struct {
	h     *httpBase
	cfg   Config
	facts map[string]any
}

func (kubernetesConnector) Open(ctx context.Context, g Dialer, cfg Config, secret []byte) (Session, error) {
	token := strings.TrimSpace(string(secret))
	if token == "" {
		return nil, errors.New("a bearer token is required")
	}
	h, err := newHTTPBase(g, cfg.str("apiServer", ""), 30*time.Second)
	if err != nil {
		return nil, err
	}
	if ca := strings.TrimSpace(cfg.str("caCert", "")); ca != "" {
		pool := x509.NewCertPool()
		if !pool.AppendCertsFromPEM([]byte(ca)) {
			return nil, errors.New("caCert could not be parsed")
		}
		t := g.Transport()
		t.TLSClientConfig = &tls.Config{RootCAs: pool, MinVersion: tls.VersionTLS12}
		h.client.Transport = t
	}
	h.header["Authorization"] = "Bearer " + token
	s := &k8sSession{h: h, cfg: cfg, facts: map[string]any{}}
	pctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	var ver struct {
		GitVersion string `json:"gitVersion"`
	}
	if err := h.getJSON(pctx, "/version", nil, &ver); err != nil {
		return nil, err
	}
	s.facts["serverVersion"] = ver.GitVersion
	return s, nil
}

func (s *k8sSession) Facts() map[string]any          { return s.facts }
func (s *k8sSession) Ping(ctx context.Context) error { return s.h.getJSON(ctx, "/version", nil, nil) }
func (s *k8sSession) Close() error                   { return nil }

func (s *k8sSession) ns(a args) string {
	if n := strings.TrimSpace(a.str("namespace")); n != "" {
		return n
	}
	return s.cfg.str("namespace", "default")
}

var k8sKinds = map[string]struct{ group, plural string }{
	"pod": {"api/v1", "pods"}, "service": {"api/v1", "services"}, "configmap": {"api/v1", "configmaps"}, "namespace": {"api/v1", "namespaces"}, "node": {"api/v1", "nodes"},
	"deployment": {"apis/apps/v1", "deployments"}, "statefulset": {"apis/apps/v1", "statefulsets"}, "daemonset": {"apis/apps/v1", "daemonsets"},
	"job": {"apis/batch/v1", "jobs"}, "cronjob": {"apis/batch/v1", "cronjobs"}, "ingress": {"apis/networking.k8s.io/v1", "ingresses"},
}

func (s *k8sSession) list(ctx context.Context, group, plural, ns string, q url.Values) (map[string]any, error) {
	path := "/" + group + "/" + plural
	if ns != "" {
		path = "/" + group + "/namespaces/" + url.PathEscape(ns) + "/" + plural
	}
	if q == nil {
		q = url.Values{}
	}
	q.Set("limit", fmt.Sprint(s.cfg.integer("maxItems", 100, 1, 500)))
	var out map[string]any
	if err := s.h.getJSON(ctx, path, q, &out); err != nil {
		return nil, err
	}
	return out, nil
}

func items(out map[string]any) []map[string]any {
	var res []map[string]any
	if arr, ok := out["items"].([]any); ok {
		for _, it := range arr {
			if m, ok := it.(map[string]any); ok {
				res = append(res, m)
			}
		}
	}
	return res
}

func dig(m map[string]any, path ...string) any {
	var cur any = m
	for _, p := range path {
		mm, ok := cur.(map[string]any)
		if !ok {
			return nil
		}
		cur = mm[p]
	}
	return cur
}

func (s *k8sSession) Call(ctx context.Context, name string, raw json.RawMessage) (*Result, error) {
	a, err := parseArgs(raw)
	if err != nil {
		return errResult("%v", err), nil
	}
	ro := s.cfg.ReadOnly()
	switch name {
	case "namespaces":
		out, err := s.list(ctx, "api/v1", "namespaces", "", nil)
		if err != nil {
			return errResult("%v", err), nil
		}
		var rows [][]any
		for _, it := range items(out) {
			rows = append(rows, []any{dig(it, "metadata", "name"), dig(it, "status", "phase"), dig(it, "metadata", "creationTimestamp")})
		}
		return &Result{Text: table([]string{"namespace", "status", "created"}, rows, false)}, nil
	case "pods":
		q := url.Values{}
		if sel := strings.TrimSpace(a.str("selector")); sel != "" {
			q.Set("labelSelector", sel)
		}
		out, err := s.list(ctx, "api/v1", "pods", s.ns(a), q)
		if err != nil {
			return errResult("%v", err), nil
		}
		var rows [][]any
		for _, it := range items(out) {
			restarts := 0.0
			ready, total := 0, 0
			if cs, ok := dig(it, "status", "containerStatuses").([]any); ok {
				for _, c := range cs {
					cm, _ := c.(map[string]any)
					total++
					if r, ok := cm["restartCount"].(float64); ok {
						restarts += r
					}
					if rd, ok := cm["ready"].(bool); ok && rd {
						ready++
					}
				}
			}
			rows = append(rows, []any{dig(it, "metadata", "name"), dig(it, "status", "phase"), fmt.Sprintf("%d/%d", ready, total), int(restarts), dig(it, "spec", "nodeName"), dig(it, "metadata", "creationTimestamp")})
		}
		return &Result{Text: table([]string{"pod", "phase", "ready", "restarts", "node", "created"}, rows, false)}, nil
	case "deployments":
		out, err := s.list(ctx, "apis/apps/v1", "deployments", s.ns(a), nil)
		if err != nil {
			return errResult("%v", err), nil
		}
		var rows [][]any
		for _, it := range items(out) {
			var images []string
			if cs, ok := dig(it, "spec", "template", "spec", "containers").([]any); ok {
				for _, c := range cs {
					if cm, ok := c.(map[string]any); ok {
						images = append(images, fmt.Sprint(cm["image"]))
					}
				}
			}
			rows = append(rows, []any{dig(it, "metadata", "name"), fmt.Sprintf("%v/%v", orZero(dig(it, "status", "readyReplicas")), orZero(dig(it, "spec", "replicas"))), strings.Join(images, ", ")})
		}
		return &Result{Text: table([]string{"deployment", "ready", "images"}, rows, false)}, nil
	case "services":
		out, err := s.list(ctx, "api/v1", "services", s.ns(a), nil)
		if err != nil {
			return errResult("%v", err), nil
		}
		var rows [][]any
		for _, it := range items(out) {
			var ports []string
			if ps, ok := dig(it, "spec", "ports").([]any); ok {
				for _, p := range ps {
					if pm, ok := p.(map[string]any); ok {
						ports = append(ports, fmt.Sprintf("%v/%v", pm["port"], pm["protocol"]))
					}
				}
			}
			rows = append(rows, []any{dig(it, "metadata", "name"), dig(it, "spec", "type"), dig(it, "spec", "clusterIP"), strings.Join(ports, " ")})
		}
		return &Result{Text: table([]string{"service", "type", "cluster ip", "ports"}, rows, false)}, nil
	case "logs":
		pod := strings.TrimSpace(a.str("pod"))
		if pod == "" {
			return errResult("pod is required"), nil
		}
		q := url.Values{"tailLines": {fmt.Sprint(a.integer("tail", 200, 1, 5000))}}
		if c := strings.TrimSpace(a.str("container")); c != "" {
			q.Set("container", c)
		}
		if a.boolean("previous") {
			q.Set("previous", "true")
		}
		st, data, err := s.h.do(ctx, http.MethodGet, "/api/v1/namespaces/"+url.PathEscape(s.ns(a))+"/pods/"+url.PathEscape(pod)+"/log", q, nil, map[string]string{"Accept": "text/plain"})
		if err != nil {
			return errResult("%v", err), nil
		}
		if st >= 300 {
			return errResult("%v", httpErr(st, data)), nil
		}
		return &Result{Text: clipOutput(string(data))}, nil
	case "describe":
		k, ok := k8sKinds[strings.ToLower(strings.TrimSpace(a.str("kind")))]
		if !ok {
			return errResult("unknown kind; use pod, deployment, service, configmap, node, ingress, job, cronjob, statefulset, daemonset or namespace"), nil
		}
		obj := strings.TrimSpace(a.str("name"))
		if obj == "" {
			return errResult("name is required"), nil
		}
		path := "/" + k.group + "/" + k.plural + "/" + url.PathEscape(obj)
		if k.plural != "namespaces" && k.plural != "nodes" {
			path = "/" + k.group + "/namespaces/" + url.PathEscape(s.ns(a)) + "/" + k.plural + "/" + url.PathEscape(obj)
		}
		var out map[string]any
		if err := s.h.getJSON(ctx, path, nil, &out); err != nil {
			return errResult("%v", err), nil
		}
		// Drop the noisy managedFields.
		if md, ok := out["metadata"].(map[string]any); ok {
			delete(md, "managedFields")
		}
		b, _ := json.MarshalIndent(out, "", "  ")
		return &Result{Text: clipOutput(string(b))}, nil
	case "events":
		out, err := s.list(ctx, "api/v1", "events", s.ns(a), nil)
		if err != nil {
			return errResult("%v", err), nil
		}
		var rows [][]any
		list := items(out)
		for i := len(list) - 1; i >= 0 && len(rows) < 100; i-- {
			it := list[i]
			rows = append(rows, []any{dig(it, "lastTimestamp"), dig(it, "type"), dig(it, "reason"), fmt.Sprintf("%v/%v", dig(it, "involvedObject", "kind"), dig(it, "involvedObject", "name")), dig(it, "message")})
		}
		return &Result{Text: table([]string{"time", "type", "reason", "object", "message"}, rows, false)}, nil
	case "scale", "restart", "delete_pod":
		if ro {
			return errResult("%v", ErrReadOnly), nil
		}
		ns := url.PathEscape(s.ns(a))
		switch name {
		case "scale":
			dep := strings.TrimSpace(a.str("deployment"))
			if dep == "" {
				return errResult("deployment is required"), nil
			}
			body := fmt.Sprintf(`{"spec":{"replicas":%d}}`, a.integer("replicas", 1, 0, 1000))
			st, data, err := s.h.do(ctx, http.MethodPatch, "/apis/apps/v1/namespaces/"+ns+"/deployments/"+url.PathEscape(dep)+"/scale", nil, []byte(body), map[string]string{"Content-Type": "application/merge-patch+json"})
			if err != nil {
				return errResult("%v", err), nil
			}
			if st >= 300 {
				return errResult("%v", httpErr(st, data)), nil
			}
			return &Result{Text: fmt.Sprintf("scaled %s to %d", dep, a.integer("replicas", 1, 0, 1000))}, nil
		case "restart":
			dep := strings.TrimSpace(a.str("deployment"))
			if dep == "" {
				return errResult("deployment is required"), nil
			}
			body := fmt.Sprintf(`{"spec":{"template":{"metadata":{"annotations":{"exorails.net/restartedAt":%q}}}}}`, time.Now().UTC().Format(time.RFC3339))
			st, data, err := s.h.do(ctx, http.MethodPatch, "/apis/apps/v1/namespaces/"+ns+"/deployments/"+url.PathEscape(dep), nil, []byte(body), map[string]string{"Content-Type": "application/strategic-merge-patch+json"})
			if err != nil {
				return errResult("%v", err), nil
			}
			if st >= 300 {
				return errResult("%v", httpErr(st, data)), nil
			}
			return &Result{Text: "rolling restart started for " + dep}, nil
		default:
			pod := strings.TrimSpace(a.str("pod"))
			if pod == "" {
				return errResult("pod is required"), nil
			}
			st, data, err := s.h.do(ctx, http.MethodDelete, "/api/v1/namespaces/"+ns+"/pods/"+url.PathEscape(pod), nil, nil, nil)
			if err != nil {
				return errResult("%v", err), nil
			}
			if st >= 300 {
				return errResult("%v", httpErr(st, data)), nil
			}
			return &Result{Text: "deleted pod " + pod}, nil
		}
	}
	return nil, ErrUnknownTool
}

func orZero(v any) any {
	if v == nil {
		return 0
	}
	return v
}
