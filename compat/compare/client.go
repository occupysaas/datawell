package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime"
	"net"
	"net/http"
	"net/url"
	"strings"
	"time"
)

// errSlowDown means that the workspace asked for fewer requests.
var errSlowDown = errors.New("the workspace asked us to slow down, so the run stopped")

const maxAnswer = 4 << 20

type client struct {
	base    *url.URL
	token   string
	http    *http.Client
	pause   time.Duration
	last    time.Time
	private *private
}

type answer struct {
	status int
	media  string
	body   any
}

func newClient(address, token string, mayUse bool) (*client, error) {
	if address == "" || token == "" {
		return nil, errors.New("set COMPARE_URL and COMPARE_TOKEN")
	}
	base, err := url.Parse(address)
	// The address itself is private, so no message repeats it.
	if err != nil || base.Host == "" || base.User != nil || strings.Trim(base.Path, "/") != "" || base.RawQuery != "" || base.Fragment != "" {
		return nil, errors.New("COMPARE_URL must be an address such as https://host, without a path")
	}
	local := base.Hostname() == "localhost" || net.ParseIP(base.Hostname()).IsLoopback()
	if base.Scheme != "https" && (base.Scheme != "http" || !local) {
		return nil, errors.New("COMPARE_URL must start with https, unless it is this computer")
	}
	pause := time.Second
	if local {
		pause = 0
	} else if !mayUse {
		return nil, errors.New("this makes and deletes things in someone's account. If its owner agreed, add -may-use-this-account")
	}
	c := &client{
		base:  &url.URL{Scheme: base.Scheme, Host: base.Host},
		token: token,
		pause: pause,
		http: &http.Client{
			Timeout: 90 * time.Second,
			// An answer is what we came for, and a token must not go elsewhere.
			CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
		},
		private: &private{},
	}
	c.private.add(token)
	if !local {
		c.private.add(base.Hostname())
		label, _, _ := strings.Cut(base.Hostname(), ".")
		c.private.add(label)
	}
	return c, nil
}

func (c *client) do(ctx context.Context, method, path string, body any) (answer, error) {
	if wait := c.pause - time.Since(c.last); wait > 0 {
		select {
		case <-time.After(wait):
		case <-ctx.Done():
			return answer{}, ctx.Err()
		}
	}
	defer func() { c.last = time.Now() }()
	target, err := url.Parse(path)
	if err != nil || target.Host != "" || !strings.HasPrefix(target.Path, "/api/") || strings.Contains(target.Path, "..") {
		return answer{}, errors.New("a path didn't stay under /api/")
	}
	var reader io.Reader
	if body != nil {
		text, err := json.Marshal(body)
		if err != nil {
			return answer{}, err
		}
		reader = bytes.NewReader(text)
	}
	request, err := http.NewRequestWithContext(ctx, method, c.base.ResolveReference(target).String(), reader)
	if err != nil {
		return answer{}, errors.New("a request couldn't be made")
	}
	request.Header.Set("Authorization", "Bearer "+c.token)
	request.Header.Set("Accept", "application/json")
	request.Header.Set("User-Agent", "datawell-compare")
	if body != nil {
		request.Header.Set("Content-Type", "application/json")
	}
	response, err := c.http.Do(request)
	if err != nil {
		// The usual message has the whole address in it.
		var wrapped *url.Error
		if errors.As(err, &wrapped) && wrapped.Timeout() {
			return answer{}, errors.New("no answer in time")
		}
		if ctx.Err() != nil {
			return answer{}, ctx.Err()
		}
		return answer{}, errors.New("no connection to the workspace")
	}
	defer response.Body.Close()
	text, err := io.ReadAll(io.LimitReader(response.Body, maxAnswer+1))
	if err != nil {
		return answer{}, errors.New("an answer broke off")
	}
	if len(text) > maxAnswer {
		return answer{}, errors.New("an answer was too large")
	}
	result := answer{status: response.StatusCode}
	result.media, _, _ = mime.ParseMediaType(response.Header.Get("Content-Type"))
	if result.media == "application/json" || strings.HasSuffix(result.media, "+json") {
		decoder := json.NewDecoder(bytes.NewReader(text))
		decoder.UseNumber()
		if len(bytes.TrimSpace(text)) > 0 {
			if err := decoder.Decode(&result.body); err != nil {
				return result, fmt.Errorf("status %d with broken JSON", result.status)
			}
		}
	}
	if result.status == http.StatusTooManyRequests {
		return result, errSlowDown
	}
	return result, nil
}
