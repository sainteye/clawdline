package cloud

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"io"
	"net/http"
	"net/url"
	"strings"

	"github.com/sainteye/clawdline/internal/app/cloudops"
	domaincloud "github.com/sainteye/clawdline/internal/domain/cloud"
	"github.com/sainteye/clawdline/internal/transport/cloud/cloudport"
)

// Router dispatches Cloud operations in-process against this daemon's own HTTP
// handler so Cloud requests share the exact gate, capabilities, and refusals of
// local paired browsers without a loopback socket.
type Router struct {
	Handler     http.Handler // daemon HTTP handler, gate and all
	Authorize   func(r *http.Request)
	Host        string // defaults to 127.0.0.1
	AppOrigin   string // hosted console origin carried in context via WithAppOrigin
	ViewerGrant func(context.Context, string, string, ed25519.PublicKey) (cloudport.AssistantViewerGrant, error)
}

// Do dispatches one request and returns what the route answered.
func (r Router) Do(ctx context.Context, req cloudops.LocalRequest) (cloudops.LocalResponse, error) {
	if r.Handler == nil {
		return cloudops.LocalResponse{}, errNoHandler
	}
	target := req.Path
	if len(req.Query) > 0 {
		values := url.Values{}
		for key, value := range req.Query {
			values.Set(key, value)
		}
		target += "?" + values.Encode()
	}
	method := req.Method
	if method == "" {
		method = http.MethodGet
	}
	// The path is already escaped where it needed to be — a tmux pane is
	// `%19` — so the target is parsed rather than re-encoded, and the
	// original spelling is what the routes split on.
	parsed, err := url.ParseRequestURI(target)
	if err != nil {
		return cloudops.LocalResponse{}, routerError("that is not a route: " + target)
	}
	host := r.Host
	if host == "" {
		host = "127.0.0.1"
	}
	request := (&http.Request{
		Method: method, URL: parsed, Proto: "HTTP/1.1", ProtoMajor: 1, ProtoMinor: 1,
		Header: http.Header{}, Host: host, RequestURI: target,
		Body:          io.NopCloser(bytes.NewReader(req.Body)),
		ContentLength: int64(len(req.Body)),
	}).WithContext(withCloudViewer(WithAppOrigin(withViaCloud(ctx), r.AppOrigin), req.Viewer))
	if req.Viewer != "" && r.ViewerGrant != nil {
		grant := func(ctx context.Context, account string) (cloudport.AssistantViewerGrant, error) {
			return r.ViewerGrant(ctx, account, req.Viewer, req.ViewerKey)
		}
		request = request.WithContext(context.WithValue(request.Context(), viewerGrantKey{}, grant))
	}
	if len(req.Body) > 0 {
		// The gate refuses a change whose body is neither JSON nor nothing,
		// because a page elsewhere can post a form without asking and cannot
		// post JSON without this daemon agreeing first.
		request.Header.Set("Content-Type", "application/json")
	}
	for key, value := range req.Header {
		request.Header.Set(key, value)
	}
	if r.Authorize != nil {
		r.Authorize(request)
	}
	out := &recorder{header: http.Header{}}
	r.Handler.ServeHTTP(out, request)
	return cloudops.LocalResponse{
		Status:         out.statusOr(http.StatusOK),
		Body:           out.body.Bytes(),
		ContentType:    mediaType(out.header.Get("Content-Type")),
		FixedDetailKey: out.fixedDetailKey,
	}, nil
}

type viaCloudKey struct{}

func withViaCloud(ctx context.Context) context.Context {
	return context.WithValue(ctx, viaCloudKey{}, true)
}

// ViaCloud reports whether ctx came from Router (carried in context, never a header).
func ViaCloud(ctx context.Context) bool {
	via, _ := ctx.Value(viaCloudKey{}).(bool)
	return via
}

type viaCloudRelayKey struct{}

func withCloudRelay(ctx context.Context) context.Context {
	return context.WithValue(ctx, viaCloudRelayKey{}, true)
}

// viaCloudRelay reports whether ctx came from a non-direct Cloud relay request,
// where the relay already enforces durable account revocation. Direct-carrier
// and unmarked contexts fail closed to the tighter direct/terminal roster bound.
func viaCloudRelay(ctx context.Context) bool {
	via, _ := ctx.Value(viaCloudRelayKey{}).(bool)
	return via
}

type cloudViewerKey struct{}

func withCloudViewer(ctx context.Context, viewer string) context.Context {
	if viewer == "" {
		return ctx
	}
	return context.WithValue(ctx, cloudViewerKey{}, viewer)
}

// CloudViewerOf returns the verified Cloud viewer device id carried in ctx
// (never a forgeable header), or "" for non-Cloud requests.
func CloudViewerOf(ctx context.Context) string {
	viewer, _ := ctx.Value(cloudViewerKey{}).(string)
	return viewer
}

type viewerGrantKey struct{}

// CloudViewerGrant rechecks the transport's authenticated viewer. A socket
// request cannot provide this proof through any header or request field.
func CloudViewerGrant(ctx context.Context, account string) (cloudport.AssistantViewerGrant, error) {
	resolve, _ := ctx.Value(viewerGrantKey{}).(func(context.Context, string) (cloudport.AssistantViewerGrant, error))
	if resolve == nil {
		return cloudport.AssistantViewerGrant{}, domaincloud.ErrViewerNotPinned
	}
	return resolve(ctx, account)
}

// LocalAuthorizer stamps an in-process request with this machine's own
// credentials so it passes through the same gate and capability checks as a
// local browser.
func LocalAuthorizer(localToken, machineToken string) func(*http.Request) {
	return func(r *http.Request) {
		if localToken != "" {
			r.Header.Set("Authorization", "Bearer "+localToken)
		}
		if machineToken != "" && machineScoped(r.URL.Path) {
			r.Header.Set("X-Clawdline-Orchestrator", machineToken)
		}
		r.Header.Set("Origin", "http://127.0.0.1")
		r.Header.Set("Sec-Fetch-Site", "same-origin")
	}
}

type appOriginKey struct{}

// WithAppOrigin marks a request as answered on behalf of the hosted console at
// origin (carried in context rather than a forgeable header).
func WithAppOrigin(ctx context.Context, origin string) context.Context {
	if origin == "" {
		return ctx
	}
	return context.WithValue(ctx, appOriginKey{}, origin)
}

// AppOriginOf returns the hosted console origin carried on ctx, or "".
func AppOriginOf(ctx context.Context) string {
	origin, _ := ctx.Value(appOriginKey{}).(string)
	return origin
}

func machineScoped(path string) bool {
	return strings.HasPrefix(path, "/v1/orchestrator/") || path == "/v1/board"
}

// recorder captures one in-process handler response for Cloud sealing.
type recorder struct {
	header         http.Header
	status         int
	body           bytes.Buffer
	fixedDetailKey string
}

func (r *recorder) ClawdlineFixedRefusalKey(key string) { r.fixedDetailKey = key }
func (r *recorder) Header() http.Header                 { return r.header }
func (r *recorder) WriteHeader(status int) {
	if r.status == 0 {
		r.status = status
	}
}
func (r *recorder) Write(p []byte) (int, error) {
	if r.status == 0 {
		r.status = http.StatusOK
	}
	return r.body.Write(p)
}
func (r *recorder) statusOr(fallback int) int {
	if r.status == 0 {
		return fallback
	}
	return r.status
}

func mediaType(header string) string { return strings.TrimSpace(header) }

type routerError string

func (e routerError) Error() string { return string(e) }

const errNoHandler = routerError("this Cloud router was built without a handler")
