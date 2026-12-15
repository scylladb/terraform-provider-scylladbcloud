package scylla

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	stdpath "path"
	"runtime"
	"time"

	"github.com/scylladb/terraform-provider-scylladbcloud/internal/scylla/model"
	v2scylla "github.com/scylladb/terraform-provider-scylladbcloud/internal/scylla/v2"
	"github.com/scylladb/terraform-provider-scylladbcloud/internal/tfcontext"

	"github.com/eapache/go-resiliency/retrier"
	"github.com/hashicorp/terraform-plugin-log/tflog"
)

const (
	defaultTimeout              = 60 * time.Second
	retriesAllowed              = 3
	maxResponseBodyLength int64 = 1 << 20
)

// Client represents a client to call the Scylla Cloud API
type Client struct {
	Meta *Cloudmeta

	// Headers holds headers that will be set for all http requests.
	Headers http.Header

	// API endpoint
	Endpoint *url.URL

	// Token is the API token used to authenticate requests.
	Token string

	// ErrCodes provides a human-readable translation of ScyllaDB API errors.
	ErrCodes map[string]string // code -> message

	// HTTPClient is the underlying HTTP client used to run the requests.
	// It may be overloaded but a default one is provided in ``NewClient`` by default.
	HTTPClient *http.Client

	// AccountID holds the account ID used in requests to the API.
	AccountID int64

	// Retry is used to retry requests to the API.
	Retry *retrier.Retrier

	// RetryOnce is used for requests that the API must not run twice.
	RetryOnce *retrier.Retrier

	// PollInterval is how often cluster requests are polled.
	PollInterval time.Duration

	// V2 is the client to call the V2 API, it does not require costly
	// metadata building.
	V2 *v2scylla.Client
}

// UserAgent returns the User-Agent header for the Terraform version
// tfVersion, or for an unknown version when tfVersion is "".
func UserAgent(tfVersion string) string {
	sysinfo := "(" + runtime.GOOS + "/" + runtime.GOARCH + ")"

	if tfVersion != "" {
		return "Terraform/" + tfVersion + "(" + sysinfo + ")"
	}

	return "Terraform/0.11+compatible (" + sysinfo + ")"
}

func NewClient(endpoint, token, useragent, trace string, metadata bool) (*Client, error) {
	errCodes, err := parse(codes, codesDelim, codesFunc)
	if err != nil {
		return nil, fmt.Errorf("failed to parse error codes: %w", err)
	}

	end, err := url.Parse(endpoint)
	if err != nil {
		return nil, err
	}

	ctx := context.Background()
	backoff := retrier.ExponentialBackoff(5, 5*time.Second)
	retry := retrier.New(backoff, DefaultClassifier)

	c := &Client{
		Token:        token,
		ErrCodes:     errCodes,
		Headers:      make(http.Header),
		HTTPClient:   &http.Client{Timeout: defaultTimeout},
		Retry:        retry,
		RetryOnce:    retrier.New(backoff, OnceClassifier),
		PollInterval: DefaultPollInterval,
		Endpoint:     end,
		V2: v2scylla.New(
			v2scylla.WithRetryPolicy(retry),
			v2scylla.WithUserAgent(useragent),
			v2scylla.WithTrace(trace),
			v2scylla.WithBaseURL(endpoint),
			v2scylla.WithGlobalCookieJar(),
		),
	}

	c.Headers.Set("Authorization", "Bearer "+c.Token)
	c.Headers.Set("Accept", "application/json; charset=utf-8")
	c.Headers.Set("User-Agent", useragent)
	if trace != "" {
		c.Headers.Set(v2scylla.TraceHeader, trace)
	}

	if metadata {
		if c.Meta, err = BuildCloudmeta(ctx, c); err != nil {
			return nil, fmt.Errorf("error building metadata: %w", err)
		}
		if err = c.findAndSaveAccountID(ctx); err != nil {
			return nil, err
		}
	}

	return c, nil
}

func (c *Client) newHttpRequest(ctx context.Context, method, path string, reqBody interface{}, query ...string) (*http.Request, error) {
	var body []byte
	var err error

	if reqBody != nil {
		body, err = json.Marshal(reqBody)
		if err != nil {
			return nil, err
		}
	}

	url := *c.Endpoint
	url.Path = stdpath.Join("/", url.Path, path)

	req, err := http.NewRequestWithContext(ctx, method, url.String(), bytes.NewReader(body))
	if err != nil {
		return nil, err
	}

	req.Header = c.Headers.Clone()
	if body != nil {
		req.Header.Add("Content-Type", "application/json;charset=utf-8")
	}

	if len(query) != 0 {
		if len(query)%2 != 0 {
			return nil, errors.New("odd number of query arguments")
		}

		q := req.URL.Query()
		for i := 0; i < len(query); i += 2 {
			q.Set(query[i], query[i+1])
		}
		req.URL.RawQuery = q.Encode()
	}

	tflog.Trace(ctx, "api call prepared: "+req.Method+" "+req.URL.String(), map[string]interface{}{
		"host":        req.Host,
		"remote_addr": req.RemoteAddr,
		"body":        logBody(body),
	})

	return req, nil
}

func (c *Client) retryCall(ctx context.Context, r *retrier.Retrier, method, path string, reqBody, resType interface{}, query ...string) error {
	return r.RunCtx(ctx, func(ctx context.Context) error {
		return c.call(ctx, method, path, reqBody, resType, query...)
	})
}

func (c *Client) call(ctx context.Context, method, path string, reqBody, resType interface{}, query ...string) error {
	ctx = tfcontext.AddHttpRequestInfo(ctx, method, path)

	req, err := c.newHttpRequest(ctx, method, path, reqBody, query...)
	if err != nil {
		return err
	}
	req = req.WithContext(ctx)

	resp, err := c.HTTPClient.Do(req)
	if err != nil {
		return err
	}
	defer func() { _ = resp.Body.Close() }()

	var (
		buf  bytes.Buffer
		body = io.TeeReader(
			io.LimitReader(resp.Body, maxResponseBodyLength),
			&buf,
		)
	)

	if p, ok := resType.(*[]byte); ok {
		if *p, err = io.ReadAll(body); err != nil {
			traceResponse(ctx, "failed to read body: "+err.Error(), resp, logRawBody(buf.Bytes()), err)
			return fmt.Errorf("error reading body: %w", err)
		}

		traceResponse(ctx, "api call succeeded", resp, logRawBody(buf.Bytes()), nil)
		return nil
	}

	d := json.NewDecoder(body)
	d.UseNumber()

	data := struct {
		Error string      `json:"error"`
		Data  interface{} `json:"data"`
	}{"", resType}

	if err := d.Decode(&data); err != nil {
		traceResponse(ctx, "failed to unmarshal data: "+err.Error(), resp, logBody(buf.Bytes()), err)

		err = makeError("the provider cannot read the API reply: "+err.Error(), c.ErrCodes, resp)

		return err
	}

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		if data.Error == "" {
			data.Error = http.StatusText(resp.StatusCode)
		}
	}

	if data.Error != "" {
		err = makeError(data.Error, c.ErrCodes, resp)
		traceResponse(ctx, "api returned error: "+err.Error(), resp, logBody(buf.Bytes()), err)
		return err
	}

	traceResponse(ctx, "api call succeeded", resp, logBody(buf.Bytes()), nil)
	return nil
}

// traceResponse writes a response to the trace log. body comes from logBody
// or logRawBody, so no secret from the body gets into the log.
func traceResponse(ctx context.Context, msg string, resp *http.Response, body string, err error) {
	fields := map[string]interface{}{
		"code":   resp.StatusCode,
		"status": resp.Status,
		"body":   body,
	}
	if err != nil {
		fields["error"] = err.Error()
	}
	tflog.Trace(ctx, msg, fields)
}

func (c *Client) get(ctx context.Context, path string, resultType interface{}, query ...string) error {
	return c.retryCall(ctx, c.Retry, http.MethodGet, path, nil, resultType, query...)
}

// post uses RetryOnce, because a POST is not safe to send twice: most POST
// endpoints create an object. See OnceClassifier.
func (c *Client) post(ctx context.Context, path string, requestBody, resultType interface{}) error {
	return c.retryCall(ctx, c.RetryOnce, http.MethodPost, path, requestBody, resultType)
}

func (c *Client) patch(ctx context.Context, path string, requestBody, resultType interface{}) error {
	return c.retryCall(ctx, c.Retry, http.MethodPatch, path, requestBody, resultType)
}

func (c *Client) delete(ctx context.Context, path string, resultType interface{}) error {
	return c.retryCall(ctx, c.Retry, http.MethodDelete, path, nil, resultType)
}

func (c *Client) put(ctx context.Context, path string, requestBody, resultType interface{}) error {
	return c.retryCall(ctx, c.Retry, http.MethodPut, path, requestBody, resultType)
}

// queueRequest sends a call that queues a cluster request, and returns the
// request. It uses RetryOnce, because each call that the API accepts queues
// a new request.
func (c *Client) queueRequest(ctx context.Context, method, path string, requestBody any) (*model.ClusterRequest, error) {
	var result model.ClusterRequest
	if err := c.retryCall(ctx, c.RetryOnce, method, path, requestBody, &result); err != nil {
		return nil, err
	}
	return &result, nil
}

func (c *Client) findAndSaveAccountID(ctx context.Context) error {
	var result struct {
		AccountID int64 `json:"accountId"`
	}

	if err := c.get(ctx, "/account/default", &result); err != nil {
		return err
	}

	c.AccountID = result.AccountID

	return nil
}
