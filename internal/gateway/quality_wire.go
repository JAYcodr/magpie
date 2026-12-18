package gateway

import (
	"bufio"
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"io"
	"net"
	"net/http"
	"strings"

	"github.com/tidwall/gjson"
	"github.com/yetone/magpie/internal/provider"
)

var errQuality = errors.New("quality guard: request interrupted")

func upstream529(b []byte) bool { return wireError(b) == "529" }
func wireError(b []byte) string {
	if !gjson.ValidBytes(b) {
		return ""
	}
	v := gjson.ParseBytes(b)
	var e gjson.Result
	switch v.Get("type").String() {
	case "response.failed":
		e = v.Get("response.error")
	case "error", "response.error", "":
		e = v.Get("error")
		if !e.IsObject() && v.Get("type").String() == "error" {
			e = v
		}
	default:
		return ""
	}
	if !e.IsObject() {
		return ""
	}
	for _, k := range []string{"code", "status", "status_code", "http_status"} {
		if e.Get(k).String() == "529" {
			return "529"
		}
	}
	for _, key := range []string{"code", "type"} {
		switch v := e.Get(key).String(); v {
		case "server_is_overloaded", "overloaded_error", "rate_limit_exceeded", "invalid_api_key", "429", "401", "403":
			return v
		}
	}
	return "other"
}

func (a *qualityPermit) inspect(b []byte) bool {
	e := &a.evidence
	if code := wireError(b); code != "" {
		e.ErrorCode = code
		switch code {
		case "529":
			e.Class = "structured_529"
			return true
		case "overloaded_error", "server_is_overloaded":
			e.Class = "overload"
		}
	}
	return false
}

const maxQualityBody = 32 << 20

type qualityStream struct {
	io.ReadCloser
	a       *qualityPermit
	scanner *bufio.Scanner
	ready   bytes.Buffer
}

func (s *qualityStream) Read(p []byte) (int, error) {
	if code, _ := s.a.failure(); code != 0 {
		return 0, errQuality
	}
	if s.ready.Len() != 0 {
		return s.ready.Read(p)
	}
	var data bytes.Buffer
	for s.scanner.Scan() {
		line := bytes.TrimSuffix(s.scanner.Bytes(), []byte("\r"))
		if s.ready.Len()+len(line) > maxQualityBody {
			return 0, errQuality
		}
		s.ready.Write(line)
		s.ready.WriteByte('\n')
		if v, ok := bytes.CutPrefix(line, []byte("data:")); ok {
			data.Write(bytes.TrimSpace(v))
			data.WriteByte('\n')
		}
		if len(line) == 0 {
			break
		}
	}
	switch gjson.GetBytes(data.Bytes(), "type").String() {
	case "response.completed":
		s.a.evidence.Terminal = "completed"
	case "response.failed", "error", "response.error":
		s.a.evidence.Terminal = "failed"
	}
	if string(bytes.TrimSpace(data.Bytes())) == "[DONE]" {
		s.a.evidence.Terminal = "completed"
	}
	if s.a.inspect(data.Bytes()) {
		s.a.evidence.Terminal = "interrupted"
		s.ready.Reset()
		s.a.fail(529, "HTTP 529 · quality guard interrupted the stream")
		return 0, errQuality
	}
	if err := s.scanner.Err(); err != nil {
		s.a.transport(err)
		s.a.evidence.Terminal = "interrupted"
		return 0, err
	}
	if code, _ := s.a.failure(); code != 0 {
		return 0, errQuality
	}
	return s.ready.Read(p)
}

// This is the last step after signing. No authentication retry, redirect,
// vendor fallback or second use of the permit can replay this request.
func (a *qualityPermit) send(client *http.Client, p provider.Provider, req *http.Request, model string) (*http.Response, error) {
	// The chosen key must actually sign the request. A custom header
	// overriding authorization must never confer a pass on another key.
	signed := p.Account == nil && p.Key != "" && req.Header.Get("Authorization") == "Bearer "+p.Key
	if p.Account != nil {
		ws := req.Header.Get("ChatGPT-Account-ID")
		signed = p.Account.Agent == "codex" && ws != "" && sha256.Sum256([]byte(ws)) == a.target.workspace
	}
	if !signed || !a.authorize(req.Context(), p, model) {
		a.fail(403, "quality guard: unverified destination or replay")
		return nil, errQuality
	}
	one := *client
	one.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	req.GetBody = nil
	req.Header.Del("Idempotency-Key")
	req.Header.Del("X-Idempotency-Key")
	req.Header.Del("Accept-Encoding")
	e := &a.evidence
	e.Protocol = "chat"
	if strings.HasSuffix(req.URL.Path, "/responses") {
		e.Protocol = "responses"
	}
	e.Stage = "transport"
	res, err := p.Do(&one, req)
	if err != nil {
		a.transport(err)
		var ne net.Error
		if errors.Is(err, context.DeadlineExceeded) || errors.As(err, &ne) && ne.Timeout() {
			a.fail(504, "upstream timeout")
		} else if !errors.Is(err, context.Canceled) {
			a.fail(502, "upstream connection failed")
		}
		return nil, err
	}
	e.Stage = "response"
	e.HTTP = res.StatusCode
	switch res.StatusCode {
	case 529:
		e.Class = "http_529"
	case 401, 403:
		e.Class = "auth"
	case 429:
		e.Class = "rate_limit"
	case 408, 504:
		e.Class = "timeout"
	default:
		if res.StatusCode >= 500 {
			e.Class = "server_error"
		}
	}
	if res.StatusCode == 529 {
		a.fail(529, "HTTP 529 · account isolated")
		res.Body.Close()
		return nil, errQuality
	}
	if strings.Contains(res.Header.Get("Content-Type"), "text/event-stream") && res.StatusCode < 400 {
		e.Stage = "stream"
		e.Terminal = "incomplete"
		sc := bufio.NewScanner(res.Body)
		sc.Buffer(nil, maxQualityBody)
		res.Body = &qualityStream{ReadCloser: res.Body, scanner: sc, a: a}
		return res, nil
	}
	defer res.Body.Close()
	b, err := io.ReadAll(io.LimitReader(res.Body, maxQualityBody+1))
	if err != nil || len(b) > maxQualityBody {
		a.transport(err)
		a.fail(502, "incomplete upstream response")
		return nil, errQuality
	}
	if a.inspect(b) {
		a.fail(529, "upstream error 529 · account isolated")
		return nil, errQuality
	}
	switch res.StatusCode {
	case 429:
		a.fail(429, "upstream rate limit")
	case 401, 403:
		a.fail(res.StatusCode, "upstream authentication failed")
	case 408, 504:
		a.fail(504, "upstream timeout")
	}
	if status, _ := a.failure(); status != 0 {
		return nil, errQuality
	}
	res.Body = io.NopCloser(bytes.NewReader(b))
	return res, nil
}

func (a *qualityPermit) transport(err error) {
	var ne net.Error
	switch {
	case errors.Is(err, context.Canceled):
		a.evidence.Class = "canceled"
	case errors.Is(err, context.DeadlineExceeded) || errors.As(err, &ne) && ne.Timeout():
		a.evidence.Class = "timeout"
	default:
		a.evidence.Class = "disconnect"
	}
}
