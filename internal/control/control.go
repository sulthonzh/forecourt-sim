// SPDX-License-Identifier: Apache-2.0
// Package control is the HTTP control plane: routing, JSON plumbing
// and error envelopes. The station supplies the endpoint logic.
package control

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/sulthonzh/forecourt-sim/internal/contract"
)

// Router routes control requests; Get and Post return the status code
// and the JSON body (any marshallable value, or json.RawMessage). The
// rid argument is the request's X-Request-Id value (empty when the
// request carried none): the recording wrappers write it onto the
// transcript's ctl_req and ctl_res records. Limit, when set, bounds
// every path's request rate in ServeHTTP; Get and Post stay unlimited
// for the in-process callers (the replay engine re-runs recorded
// requests, which must never be rejected). Metrics, when set, answers
// GET and HEAD /metrics in ServeHTTP before the dispatch, so the
// scrape consumes no station sequence number and no transcript
// record.
// Observe, when set, receives every answered request's route label,
// method and status.
type Router struct {
	Get     func(path, rid string) (int, any)
	Post    func(path string, body []byte, rid string) (int, any)
	Limit   *Limiter
	Metrics func() []byte
	Observe func(endpoint, method string, status int)
}

type httpError struct {
	Error struct {
		Code    string `json:"code"`
		Message string `json:"message"`
	} `json:"error"`
}

func errorBody(code, message string) httpError {
	e := httpError{}
	e.Error.Code = code
	e.Error.Message = message
	return e
}

// ErrorBody builds the control plane error envelope.
func ErrorBody(code, message string) httpError { return errorBody(code, message) }

func (r *Router) ServeHTTP(w http.ResponseWriter, req *http.Request) {
	path := strings.TrimSuffix(req.URL.Path, "/")
	if path == "" {
		path = "/"
	}
	// the request id is ECHO-ONLY: a caller that sends X-Request-Id
	// gets the same value back on the response and on the transcript's
	// ctl_req/ctl_res records (the recording wrappers read it through
	// Get and Post's rid argument); a request without one grows none.
	// The body schemas stay frozen.
	rid := req.Header.Get("X-Request-Id")
	if rid != "" {
		w.Header().Set("X-Request-Id", rid)
	}
	if r.Limit != nil {
		if ok, retry := r.Limit.Allow(req.RemoteAddr); !ok {
			w.Header().Set("Content-Type", "application/json")
			w.Header().Set("Retry-After", strconv.FormatInt(retrySeconds(retry), 10))
			w.WriteHeader(StatusTooManyRequests)
			_ = json.NewEncoder(w).Encode(errorBody(contract.CodeRateLimited, "control plane rate limit exceeded"))
			r.observe(path, req.Method, StatusTooManyRequests)
			return
		}
	}
	if r.Metrics != nil && (req.Method == http.MethodGet || req.Method == http.MethodHead) && path == "/metrics" {
		body := r.Metrics()
		w.Header().Set("Content-Type", "text/plain; version=0.0.4; charset=utf-8")
		w.WriteHeader(StatusOK)
		_, _ = w.Write(body)
		r.observe(path, req.Method, StatusOK)
		return
	}
	var status int
	var body any
	switch req.Method {
	case http.MethodGet, http.MethodHead:
		// HEAD joins GET so a monitor's HEAD probe answers like GET
		// (net/http strips the response body itself); POST endpoints
		// still reject HEAD through the path dispatch below.
		if r.Get == nil {
			status, body = http.StatusNotFound, errorBody(contract.CodeNotFound, "no such endpoint")
			break
		}
		status, body = r.Get(path, rid)
	case http.MethodPost:
		raw, readErr := io.ReadAll(http.MaxBytesReader(w, req.Body, 1<<20))
		if readErr != nil {
			var tooLarge *http.MaxBytesError
			if errors.As(readErr, &tooLarge) {
				// a body past the cap answers HTTP 413: status only,
				// the body code stays the frozen bad_request
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(StatusRequestEntityTooLarge)
				_ = json.NewEncoder(w).Encode(errorBody(contract.CodeBadRequest, "request body exceeds the control plane's 1 MiB cap"))
				r.observe(path, req.Method, StatusRequestEntityTooLarge)
				return
			}
			// any other read error (a hangup mid-body) keeps the
			// historical path: the partial bytes reach the decoder
			// and answer bad_request from there
		}
		if r.Post == nil {
			status, body = http.StatusNotFound, errorBody(contract.CodeNotFound, "no such endpoint")
			break
		}
		status, body = r.Post(path, raw, rid)
	default:
		status, body = http.StatusNotFound, errorBody(contract.CodeNotFound, "no such endpoint")
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	r.observe(path, req.Method, status)
	enc := json.NewEncoder(w)
	if err := enc.Encode(body); err != nil {
		return
	}
}

// observe reports one answered request when an observer is wired.
// The method label folds to "other" for everything but GET and
// POST: net/http accepts any token as a request method, so the raw
// value would grow the forecourt_sim_control_requests_total series
// without bound.
func (r *Router) observe(path, method string, status int) {
	if r.Observe == nil {
		return
	}
	switch method {
	case http.MethodGet, http.MethodPost:
	default:
		method = "other"
	}
	r.Observe(routeLabel(path), method, status)
}

// routeLabel maps a request path to its metrics label: the route
// name, "root" for the index, "other" for everything the route
// table does not know.
func routeLabel(path string) string {
	switch path {
	case "/":
		return "root"
	case "/healthz", "/station", "/clock", "/devices", "/actions",
		"/faults", "/scenarios", "/snapshots", "/reset", "/oracle",
		"/recordings", "/metrics":
		return strings.TrimPrefix(path, "/")
	}
	return "other"
}

// StatusNotFound and StatusOK keep the app code readable.
const (
	StatusOK              = http.StatusOK
	StatusBadRequest      = http.StatusBadRequest
	StatusNotFound        = http.StatusNotFound
	StatusInternal        = http.StatusInternalServerError
	StatusTooManyRequests = http.StatusTooManyRequests
	// StatusRequestEntityTooLarge names the over-cap body answer (413).
	StatusRequestEntityTooLarge = http.StatusRequestEntityTooLarge
)

// retrySeconds renders the Retry-After header: whole seconds,
// rounded up, minimum one.
func retrySeconds(d time.Duration) int64 {
	s := int64((d + time.Second - 1) / time.Second)
	if s < 1 {
		return 1
	}
	return s
}
