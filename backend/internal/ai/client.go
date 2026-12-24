package ai

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"strings"
	"syscall"
	"time"

	"luxora/backend/internal/core"
)

const (
	openAIBase       = "https://api.openai.com/v1"
	openRouterBase   = "https://openrouter.ai/api/v1"
	maxResponseBytes = 4 << 20
)

// StatusError is an answer from the provider that is neither a success nor a server error.
// 429 means "too many requests, try later"; 401 and 403 mean the key is wrong. The
// provider's own message is left out on purpose: it can repeat the prompt or part of the key.
type StatusError struct{ Code int }

func (e StatusError) Error() string {
	return fmt.Sprintf("ai: the provider answered with status %d", e.Code)
}

// httpClient serves every provider.
//
// ponytail: Ollama ignores a context size sent with a request, so the server's own setting
// (OLLAMA_CONTEXT_LENGTH) must be at least the firm's ContextTokens, or Ollama silently cuts
// the prompt. Use Ollama's native API for local models if firms get this wrong.
//
// ponytail: a local model is always asked to answer without thinking first (reasoning_effort
// "none", which Ollama reads as think=false and accepts for a model that cannot think). The
// answers here are a judgement and two sentences, and on a machine without a large graphics
// card a thinking model takes minutes for each. Make it a firm's setting if one wants the
// thinking. Not yet tried against a real Ollama.
//
// ponytail: AWS recommends short-lived Bedrock keys, and this client only supports a bearer
// key an administrator pastes in. Add request signing with an IAM role if that is not enough.
//
// ponytail: no proxy support. An installation that reaches the internet only through an HTTP
// proxy cannot use a cloud provider. If one needs it, add the proxy and move the address
// check to the address the proxy is asked to connect to.
type httpClient struct {
	url     string
	model   string
	local   bool
	router  bool // the address passes requests on to other providers (OpenRouter)
	key     core.Secret
	timeout time.Duration
	http    *http.Client
}

// Options are choices made by whoever runs the installation. A firm's administrator cannot
// change them.
type Options struct {
	// AllowPrivateAddresses lets a provider's endpoint be on this machine or on a private
	// network, which is where a local model lives. Set it on a firm's own installation.
	//
	// A hosted installation shared by several firms leaves it false. The endpoint is typed in
	// by each firm's administrator, and without this limit that field could be used to make
	// the server call its own internal services.
	AllowPrivateAddresses bool
	// MaxJobsPerFirm is the most AI jobs one firm may run at once, whatever its own setting says.
	// 0 leaves it to the firm. Set it on an installation shared by several firms: they share its
	// AI workers, and one firm whose provider never answers could otherwise hold them all.
	MaxJobsPerFirm int
}

var errPrivateAddress = errors.New("the endpoint is on this machine or a private network, which this installation does not allow")

// Reserved ranges that netip's own tests do not cover. 100.64.0.0/10 is where some hosting
// companies put their internal services.
var reserved = []netip.Prefix{
	netip.MustParsePrefix("0.0.0.0/8"), netip.MustParsePrefix("100.64.0.0/10"),
	netip.MustParsePrefix("192.0.0.0/24"), netip.MustParsePrefix("198.18.0.0/15"),
	netip.MustParsePrefix("240.0.0.0/4"),
}

var nat64 = netip.MustParsePrefix("64:ff9b::/96")

// privateAddress reports whether an address is anything other than a public one.
func privateAddress(a netip.Addr) bool {
	a = a.Unmap().WithZone("")
	if nat64.Contains(a) { // an IPv4 address written inside an IPv6 one
		b := a.As16()
		a = netip.AddrFrom4([4]byte(b[12:]))
	}
	if !a.IsValid() || a.IsLoopback() || a.IsPrivate() || a.IsUnspecified() || a.IsMulticast() || a.IsLinkLocalUnicast() {
		return true
	}
	for _, p := range reserved {
		if p.Contains(a) {
			return true
		}
	}
	return false
}

// refusePrivate runs when a connection is about to be made, with the address really being
// dialled. So it also stops a host name that resolves to an internal address, including one
// that changes its answer between the check and the call.
func refusePrivate(_, address string, _ syscall.RawConn) error {
	if ap, err := netip.ParseAddrPort(address); err != nil || privateAddress(ap.Addr()) {
		return errPrivateAddress
	}
	return nil
}

func newTransport(guarded bool) *http.Transport {
	dialer := &net.Dialer{Timeout: 30 * time.Second, KeepAlive: 30 * time.Second}
	if guarded {
		dialer.Control = refusePrivate
	}
	return &http.Transport{
		// No Proxy: through one, refusePrivate would see the proxy's address, not the provider's.
		DialContext:         dialer.DialContext,
		ForceAttemptHTTP2:   true,
		MaxIdleConnsPerHost: 4,
		IdleConnTimeout:     90 * time.Second,
		TLSHandshakeTimeout: 15 * time.Second,
	}
}

// Shared by every client, so connections to a provider are reused.
var guardedTransport, openTransport = newTransport(true), newTransport(false)

// target is where a firm's settings send its requests, after every check of the address.
type target struct {
	base  *url.URL
	cloud bool
	http  *http.Client
}

// resolve checks the provider and the address. It is shared by New and ListModels, so a list
// of models can never be asked of an address that a chat request would be refused for.
func resolve(settings core.AISettings, options Options) (target, error) {
	base := strings.TrimRight(strings.TrimSpace(settings.Endpoint), "/")
	switch settings.Provider {
	case core.AIOpenAI:
		if base == "" {
			base = openAIBase
		}
	case core.AIOpenRouter:
		if base == "" {
			base = openRouterBase
		}
	case core.AIBedrock, core.AILocal:
		if base == "" {
			return target{}, fmt.Errorf("%w: the endpoint address is missing", ErrNotConfigured)
		}
	default:
		return target{}, fmt.Errorf("%w: unknown provider", ErrNotConfigured)
	}
	cloud := settings.Provider != core.AILocal
	u, err := url.Parse(base)
	if err != nil || u.Host == "" || (u.Scheme != "http" && u.Scheme != "https") {
		return target{}, fmt.Errorf("%w: the endpoint is not a web address", ErrNotConfigured)
	}
	// Only an address: the key has its own field, and nothing else belongs here.
	if u.User != nil || u.RawQuery != "" || u.ForceQuery || u.Fragment != "" {
		return target{}, fmt.Errorf("%w: the endpoint must be a plain address, with no user name, question mark or # part", ErrNotConfigured)
	}
	host := u.Hostname()
	transport := openTransport
	switch {
	case !options.AllowPrivateAddresses && u.Scheme != "https":
		return target{}, fmt.Errorf("%w: the endpoint must use https", ErrNotConfigured)
	case !options.AllowPrivateAddresses && privateHost(host):
		return target{}, fmt.Errorf("%w: %v", ErrNotConfigured, errPrivateAddress)
	// Client email and the key must not cross the internet in the clear.
	case cloud && u.Scheme != "https" && !isLoopback(host):
		return target{}, fmt.Errorf("%w: a cloud provider's endpoint must use https", ErrNotConfigured)
	}
	if !options.AllowPrivateAddresses {
		transport = guardedTransport
	}
	return target{base: u, cloud: cloud, http: &http.Client{
		Transport: transport,
		// A redirect would send the prompt to an address the administrator did not choose.
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}}, nil
}

// New builds the client for one firm's settings. The key is empty for a local model without
// one. It returns ErrNotConfigured, with the setting at fault, when the settings are not usable.
func New(settings core.AISettings, key core.Secret, options Options) (Client, error) {
	key = core.NewSecret(strings.TrimSpace(key.Reveal()))
	to, err := resolve(settings, options)
	if err != nil {
		return nil, err
	}
	model := strings.TrimSpace(settings.Model)
	if model == "" {
		return nil, fmt.Errorf("%w: the model name is missing", ErrNotConfigured)
	}
	if to.cloud && key.IsEmpty() {
		return nil, fmt.Errorf("%w: the key is missing", ErrNotConfigured)
	}
	if settings.TimeoutSeconds <= 0 {
		return nil, fmt.Errorf("%w: the timeout is missing", ErrNotConfigured)
	}
	return &httpClient{
		url:     to.base.JoinPath("chat", "completions").String(),
		model:   model,
		local:   !to.cloud,
		router:  isRouter(to.base.Hostname()),
		key:     key,
		timeout: time.Duration(settings.TimeoutSeconds) * time.Second,
		http:    to.http,
	}, nil
}

// isRouter reports whether the address belongs to OpenRouter, which serves one model through
// several providers. Some of them drop the answer's schema without saying so. Such a request
// asks for a provider that takes every parameter it was sent, and fails when there is none.
// The checks of ai/check.go hold either way; this saves answers that would only be refused.
//
// ponytail: one host name. Make it a setting if firms use another router.
func isRouter(host string) bool {
	host = strings.TrimSuffix(strings.ToLower(host), ".")
	return host == "openrouter.ai" || strings.HasSuffix(host, ".openrouter.ai")
}

func isLoopback(host string) bool {
	ip := net.ParseIP(host)
	return host == "localhost" || (ip != nil && ip.IsLoopback())
}

// privateHost is the early answer for an address written as numbers or as localhost. A name
// that resolves to a private address is caught later, by refusePrivate.
func privateHost(host string) bool {
	host = strings.TrimSuffix(strings.ToLower(host), ".")
	if host == "localhost" || strings.HasSuffix(host, ".localhost") {
		return true
	}
	ip, err := netip.ParseAddr(host)
	return err == nil && privateAddress(ip)
}

type chatMessage struct {
	Role    string `json:"role"`
	Content string `json:"content"`
}

type jsonSchema struct {
	Name   string          `json:"name"`
	Strict bool            `json:"strict"`
	Schema json.RawMessage `json:"schema"`
}

type responseFormat struct {
	Type       string     `json:"type"`
	JSONSchema jsonSchema `json:"json_schema"`
}

type chatRequest struct {
	Model               string         `json:"model"`
	Messages            []chatMessage  `json:"messages"`
	MaxCompletionTokens int            `json:"max_completion_tokens"`
	ResponseFormat      responseFormat `json:"response_format"`
	// ReasoningEffort is "none" for a local model and left out for a cloud provider, whose
	// models do not all know the field.
	ReasoningEffort string `json:"reasoning_effort,omitempty"`
	// Provider is OpenRouter's own field and is sent to OpenRouter only: OpenAI refuses a
	// request with a field it does not know.
	Provider *providerChoice `json:"provider,omitempty"`
}

type providerChoice struct {
	RequireParameters bool `json:"require_parameters"`
}

type chatResponse struct {
	Model   string `json:"model"`
	Choices []struct {
		FinishReason string `json:"finish_reason"`
		Message      struct {
			Content string  `json:"content"`
			Refusal *string `json:"refusal"`
		} `json:"message"`
	} `json:"choices"`
	Usage struct {
		PromptTokens     int `json:"prompt_tokens"`
		CompletionTokens int `json:"completion_tokens"`
	} `json:"usage"`
}

// Complete implements Client. On an error the Response still holds the latency and whatever
// token counts are known.
func (c *httpClient) Complete(ctx context.Context, request Request) (Response, error) {
	start := time.Now()
	response, err := c.complete(ctx, request)
	response.Latency = time.Since(start)
	if response.Model == "" {
		response.Model = c.model
	}
	return response, err
}

func (c *httpClient) complete(parent context.Context, request Request) (Response, error) {
	chat := chatRequest{
		Model:               c.model,
		Messages:            []chatMessage{{"system", request.System}, {"user", request.User}},
		MaxCompletionTokens: request.MaxOutputTokens,
		ResponseFormat:      responseFormat{"json_schema", jsonSchema{request.SchemaName, true, request.Schema}},
	}
	if c.local {
		chat.ReasoningEffort = "none"
	}
	if c.router {
		chat.Provider = &providerChoice{RequireParameters: true}
	}
	body, err := json.Marshal(chat)
	if err != nil {
		return Response{}, errors.New("ai: the request could not be encoded")
	}

	ctx, cancel := context.WithTimeout(parent, c.timeout)
	defer cancel()
	httpRequest, err := http.NewRequestWithContext(ctx, http.MethodPost, c.url, bytes.NewReader(body))
	if err != nil {
		return Response{}, ErrNotConfigured
	}
	httpRequest.Header.Set("Content-Type", "application/json")
	if !c.key.IsEmpty() {
		httpRequest.Header.Set("Authorization", "Bearer "+c.key.Reveal())
	}

	httpResponse, err := c.http.Do(httpRequest)
	if err != nil {
		if errors.Is(err, errPrivateAddress) {
			return Response{}, fmt.Errorf("%w: %v", ErrNotConfigured, errPrivateAddress)
		}
		return Response{}, connectionError(parent, ctx)
	}
	defer httpResponse.Body.Close()
	switch code := httpResponse.StatusCode; {
	case code >= 500:
		return Response{}, fmt.Errorf("%w (status %d)", ErrUnavailable, code)
	case code != http.StatusOK:
		return Response{}, StatusError{Code: code}
	}

	raw, err := io.ReadAll(io.LimitReader(httpResponse.Body, maxResponseBytes))
	if err != nil {
		return Response{}, connectionError(parent, ctx)
	}
	var answer chatResponse
	if json.Unmarshal(raw, &answer) != nil || len(answer.Choices) == 0 {
		return Response{}, fmt.Errorf("%w (its answer was not a chat completion)", ErrUnavailable)
	}
	choice := answer.Choices[0]
	response := Response{
		Content:          choice.Message.Content,
		Model:            answer.Model,
		PromptTokens:     answer.Usage.PromptTokens,
		CompletionTokens: answer.Usage.CompletionTokens,
	}
	switch {
	case choice.Message.Refusal != nil, choice.FinishReason == "content_filter":
		return response, ErrRefused
	case choice.FinishReason == "length":
		return response, ErrTruncated
	}
	return response, nil
}

// connectionError drops the network library's own message, which names the address.
func connectionError(parent, call context.Context) error {
	switch {
	case errors.Is(parent.Err(), context.Canceled):
		return fmt.Errorf("ai: %w", context.Canceled)
	case call.Err() != nil:
		return ErrTimeout
	}
	return ErrUnavailable
}
