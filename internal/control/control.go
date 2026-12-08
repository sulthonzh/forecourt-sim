// Package control is the HTTP control plane: routing, JSON plumbing
// and error envelopes. The station supplies the endpoint logic.
package control

import (
	"encoding/json"
	"io"
	"net/http"
	"strings"
)

// Router routes control requests; Get and Post return the status code
// and the JSON body (any marshallable value, or json.RawMessage).
type Router struct {
	Get  func(path string) (int, any)
	Post func(path string, body []byte) (int, any)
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
	var status int
	var body any
	switch req.Method {
	case http.MethodGet:
		if r.Get == nil {
			status, body = http.StatusNotFound, errorBody("not_found", "no such endpoint")
			break
		}
		status, body = r.Get(path)
	case http.MethodPost:
		raw, _ := io.ReadAll(http.MaxBytesReader(w, req.Body, 1<<20))
		if r.Post == nil {
			status, body = http.StatusNotFound, errorBody("not_found", "no such endpoint")
			break
		}
		status, body = r.Post(path, raw)
	default:
		status, body = http.StatusNotFound, errorBody("not_found", "no such endpoint")
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	enc := json.NewEncoder(w)
	if err := enc.Encode(body); err != nil {
		return
	}
}

// StatusNotFound and StatusOK keep the app code readable.
const (
	StatusOK         = http.StatusOK
	StatusBadRequest = http.StatusBadRequest
	StatusNotFound   = http.StatusNotFound
	StatusInternal   = http.StatusInternalServerError
)
