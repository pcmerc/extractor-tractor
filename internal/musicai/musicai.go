// Package musicai has the guitar track of a song split into lead and rhythm by
// Music.AI, a paid service on the internet.
//
// It is off unless whoever runs the server allows it, and even then it is used
// only when somebody asks for it, with their own key. Nothing but the guitar
// track is sent. Everything that comes back is treated as coming from a
// stranger: addresses must be Music.AI's own, sizes are limited, and the audio is
// opened by the engine, in its sandbox.
package musicai

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"regexp"
	"slices"
	"strings"
	"time"
)

// Address of the API.
const Address = "https://api.music.ai/v1"

// Dollars that Music.AI charges for each minute, as of December 2026.
const PerMinute = 0.10

// Where the service may tell us to send and fetch files. A leading dot stands for
// all names below.
var fileHosts = []string{"storage.googleapis.com", "music.ai", ".music.ai"}

// Error is a failure with a stable code, whose message is for users. The cause is
// for logs. It never holds the key or the address of a file.
type Error struct {
	Code  string
	Cause error
}

// Codes for Error.
const (
	CodeKey         = "key"
	CodeWorkflow    = "workflow"
	CodeOutputs     = "outputs"
	CodeAudio       = "audio"
	CodeRefused     = "refused"
	CodeFailed      = "failed"
	CodeTimeout     = "timeout"
	CodeUnreachable = "unreachable"
	// These are for whoever uses this package.
	CodeInterrupted = "interrupted"
	CodeEngine      = "engine"
)

var messages = map[string]string{
	CodeKey:         "Music.AI didn't accept the key. Check it in your dashboard there.",
	CodeWorkflow:    "Music.AI couldn't start that workflow. It has to take one audio file.",
	CodeOutputs:     "That workflow didn't give a lead and a rhythm guitar. Its outputs need names with \"lead\" or \"solo\", and with \"rhythm\".",
	CodeAudio:       "What that workflow gave can't be used. Its outputs need to be audio files, such as WAV, as long as the song.",
	CodeRefused:     "Music.AI refused the request. Check in your dashboard there that your account has credit.",
	CodeFailed:      "Music.AI couldn't split this guitar track.",
	CodeTimeout:     "Music.AI took too long. Try again later: a split that was paid for isn't started twice.",
	CodeUnreachable: "Music.AI can't be reached. Try again later: a split that was paid for isn't started twice.",
	CodeEngine:      "The answer from Music.AI couldn't be converted. Try again later: a split that was paid for isn't started twice.",
	CodeInterrupted: "The server was interrupted. Try again: a split that was paid for isn't started twice.",
}

// Message returns text for users. Unknown codes get the general message.
func Message(code string) string {
	if message, ok := messages[code]; ok {
		return message
	}
	return messages[CodeFailed]
}

func (e *Error) Error() string {
	if e.Cause == nil {
		return Message(e.Code)
	}
	return fmt.Sprintf("%s (%v)", Message(e.Code), e.Cause)
}

func (e *Error) Unwrap() error { return e.Cause }

// Code returns the code for any error from a Client.
func Code(err error) string {
	var known *Error
	if errors.As(err, &known) {
		return known.Code
	}
	return CodeFailed
}

func fail(code, format string, args ...any) error {
	return &Error{Code: code, Cause: fmt.Errorf(format, args...)}
}

// Client talks to the service. The key is given with every call and never kept.
type Client struct {
	base    string
	hosts   []string
	http    *http.Client
	poll    time.Duration
	timeout time.Duration // for one job there
}

// New returns a client for the API at address, which is Address except in tests.
// Only those may name more hosts for files, which are then used without https.
func New(address string, testHosts ...string) *Client {
	transport := http.DefaultTransport.(*http.Transport).Clone()
	transport.ResponseHeaderTimeout = 60 * time.Second
	client := &Client{
		base: address, hosts: testHosts, poll: 3 * time.Second, timeout: 30 * time.Minute,
		http: &http.Client{
			Transport: transport,
			// Following a redirect could hand the key or the recording to another host.
			CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
		},
	}
	if len(testHosts) > 0 {
		client.poll = 20 * time.Millisecond
	}
	return client
}

// ValidKey tells whether text can be a key: something that fits in a header.
func ValidKey(text string) bool { return keyPattern.MatchString(text) }

var (
	keyPattern      = regexp.MustCompile(`^[!-~]{8,300}$`)
	workflowPattern = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._/-]{0,199}$`)
	jobPattern      = regexp.MustCompile(`^[A-Za-z0-9_-]{1,100}$`)
)

// ValidWorkflow tells whether text can be the short name of a workflow.
func ValidWorkflow(text string) bool { return workflowPattern.MatchString(text) }

// call makes a request with small JSON bodies. It also returns the status.
func (c *Client) call(ctx context.Context, key, method, path string, body, into any) (int, error) {
	if !ValidKey(key) {
		return 0, &Error{Code: CodeKey}
	}
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	var reader io.Reader
	if body != nil {
		data, err := json.Marshal(body)
		if err != nil {
			return 0, err
		}
		reader = bytes.NewReader(data)
	}
	request, err := http.NewRequestWithContext(ctx, method, c.base+path, reader)
	if err != nil {
		return 0, err
	}
	request.Header.Set("Authorization", key) // the service wants it without "Bearer"
	if body != nil {
		request.Header.Set("Content-Type", "application/json")
	}
	response, err := c.http.Do(request)
	if err != nil {
		return 0, fail(CodeUnreachable, "%w", err)
	}
	defer response.Body.Close()
	name := method + " " + strings.SplitN(path, "/", 3)[1]
	switch status := response.StatusCode; {
	case status == http.StatusUnauthorized:
		return status, fail(CodeKey, "%s: %s", name, response.Status)
	case status == http.StatusTooManyRequests || status >= 500:
		return status, fail(CodeUnreachable, "%s: %s", name, response.Status)
	case status >= 300:
		return status, fail(CodeRefused, "%s: %s", name, response.Status)
	}
	if into == nil {
		return response.StatusCode, nil
	}
	if err := json.NewDecoder(io.LimitReader(response.Body, 1<<20)).Decode(into); err != nil {
		return response.StatusCode, fail(CodeUnreachable, "%s: %w", name, err)
	}
	return response.StatusCode, nil
}

// Workflow is something that the user set up at the service.
type Workflow struct {
	Slug string `json:"slug"`
	Name string `json:"name"`
}

// Workflows lists the user's own. Those that seem to be about guitars come first.
// It costs nothing, and so is also the way to find out whether a key is accepted.
func (c *Client) Workflows(ctx context.Context, key string) ([]Workflow, error) {
	var list struct {
		Workflows []Workflow `json:"workflows"`
	}
	if _, err := c.call(ctx, key, "GET", "/workflow?page=0&size=100", nil, &list); err != nil {
		return nil, err
	}
	found := []Workflow{}
	for _, one := range list.Workflows {
		if ValidWorkflow(one.Slug) && len(one.Name) <= 300 {
			found = append(found, one)
		}
	}
	slices.SortStableFunc(found, func(a, b Workflow) int { return b.fit() - a.fit() })
	return found, nil
}

func (w Workflow) fit() int {
	text, fit := strings.ToLower(w.Slug+" "+w.Name), 0
	for _, word := range []string{"rhythm", "lead", "solo", "guitar"} {
		if strings.Contains(text, word) {
			fit++
		}
	}
	return fit
}

// fileURL accepts only addresses where the service keeps its files. Otherwise it
// could make this server talk to others, also inside its own network.
func (c *Client) fileURL(raw string) (string, error) {
	address, err := url.Parse(raw)
	if err != nil || address.User != nil {
		return "", errors.New("unexpected address for a file")
	}
	if slices.Contains(c.hosts, address.Host) {
		return raw, nil
	}
	host := strings.ToLower(address.Host) // with the port, if there is one
	for _, allowed := range fileHosts {
		if address.Scheme == "https" && (host == allowed || allowed[0] == '.' && strings.HasSuffix(host, allowed)) {
			return raw, nil
		}
	}
	return "", fmt.Errorf("unexpected host for a file: %.100q", address.Host)
}

// Job is one guitar track to split.
type Job struct {
	Workflow string
	Input    string // path of the guitar track
	Type     string // and its content type
	// Lead and Rhythm are the paths for the answer, whose format is up to the
	// workflow. They must not exist yet.
	Lead, Rhythm string
	MaxFile      int64 // bytes of one of them
	// ID is that of an earlier attempt, which then goes on. Started is told a new
	// one, or "" when the earlier one is of no use any more.
	ID      string
	Started func(id string) error
	// Stage is told what happens now.
	Stage func(stage string)
}

// Stages, in order.
const (
	StageSending   = "sending"
	StageSplitting = "splitting"
	StageReceiving = "receiving"
)

// Split does everything but deleting the job at the service. That is up to the
// caller, once the answer is safe.
func (c *Client) Split(ctx context.Context, key string, job Job) error {
	err := c.split(ctx, key, job)
	if err != nil && ctx.Err() != nil {
		return ctx.Err()
	}
	return err
}

func (c *Client) split(ctx context.Context, key string, job Job) error {
	id := job.ID
	if id == "" {
		job.Stage(StageSending)
		var err error
		if id, err = c.start(ctx, key, job); err != nil {
			return err
		}
		if err := job.Started(id); err != nil {
			return err
		}
	}
	job.Stage(StageSplitting)
	err := c.receive(ctx, key, id, job)
	if code := Code(err); err != nil && ctx.Err() == nil && (code == CodeFailed || code == CodeOutputs) {
		// Asking again would give the same answer.
		err = errors.Join(err, job.Started(""))
	}
	return err
}

// receive waits for the job to end and gets its results.
func (c *Client) receive(ctx context.Context, key, id string, job Job) error {
	lead, rhythm, err := c.wait(ctx, key, id)
	if err != nil {
		return err
	}
	job.Stage(StageReceiving)
	for _, file := range []struct{ from, to string }{{lead, job.Lead}, {rhythm, job.Rhythm}} {
		if err := c.download(ctx, file.from, file.to, job.MaxFile); err != nil {
			return err
		}
	}
	return nil
}

func (c *Client) start(ctx context.Context, key string, job Job) (string, error) {
	if !ValidWorkflow(job.Workflow) {
		return "", &Error{Code: CodeWorkflow}
	}
	var place struct{ UploadURL, DownloadURL string }
	if _, err := c.call(ctx, key, "GET", "/upload", nil, &place); err != nil {
		return "", err
	}
	if _, err := c.fileURL(place.DownloadURL); err != nil {
		return "", fail(CodeUnreachable, "%w", err)
	}
	if err := c.upload(ctx, place.UploadURL, job.Input, job.Type); err != nil {
		return "", err
	}
	var created struct{ ID string }
	// The name is all that the service learns about the song.
	status, err := c.call(ctx, key, "POST", "/job", map[string]any{
		"name": "Guitar track", "workflow": job.Workflow, "params": map[string]string{"inputUrl": place.DownloadURL},
	}, &created)
	switch {
	case status == http.StatusNotFound || status == http.StatusUnprocessableEntity || status == http.StatusBadRequest:
		return "", &Error{Code: CodeWorkflow, Cause: errors.Unwrap(err)}
	case err != nil:
		return "", err
	case !jobPattern.MatchString(created.ID):
		return "", fail(CodeUnreachable, "no job ID")
	}
	return created.ID, nil
}

func (c *Client) upload(ctx context.Context, raw, path, contentType string) error {
	address, err := c.fileURL(raw)
	if err != nil {
		return fail(CodeUnreachable, "%w", err)
	}
	file, err := os.Open(path)
	if err != nil {
		return err
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(ctx, 15*time.Minute)
	defer cancel()
	request, err := http.NewRequestWithContext(ctx, http.MethodPut, address, file)
	if err != nil {
		return fail(CodeUnreachable, "unusable address for the upload")
	}
	request.ContentLength = info.Size()
	request.Header.Set("Content-Type", contentType)
	response, err := c.http.Do(request)
	if err != nil {
		return fail(CodeUnreachable, "upload: %w", withoutURL(err))
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		return fail(CodeUnreachable, "upload: %s", response.Status)
	}
	return nil
}

// withoutURL drops the address from an error, because whoever has it can use it.
func withoutURL(err error) error {
	var known *url.Error
	if errors.As(err, &known) {
		return known.Err
	}
	return err
}

// wait returns the addresses of the lead and the rhythm guitar.
func (c *Client) wait(ctx context.Context, key, id string) (lead, rhythm string, err error) {
	if !jobPattern.MatchString(id) {
		return "", "", fail(CodeFailed, "bad job ID")
	}
	started, lastContact := time.Now(), time.Now()
	for {
		var job struct {
			Status string
			Result json.RawMessage
			Error  struct{ Code string }
		}
		status, err := c.call(ctx, key, "GET", "/job/"+id, nil, &job)
		switch {
		case status == http.StatusNotFound || status == http.StatusForbidden: // it can belong to another account of the user
			return "", "", fail(CodeFailed, "the job is gone")
		case Code(err) == CodeUnreachable && time.Since(lastContact) < 2*time.Minute && ctx.Err() == nil:
			// It may be back in a moment.
		case err != nil:
			return "", "", err
		default:
			lastContact = time.Now()
		}
		switch job.Status {
		case "SUCCEEDED":
			return outputs(job.Result)
		case "FAILED":
			return "", "", fail(CodeFailed, "the job failed: %.40q", job.Error.Code)
		}
		if time.Since(started) > c.timeout {
			return "", "", fail(CodeTimeout, "still %.40q after %v", job.Status, c.timeout)
		}
		select {
		case <-ctx.Done():
			return "", "", ctx.Err()
		case <-time.After(c.poll):
		}
	}
}

// outputs finds the two guitars among the results, whose names are up to the user.
func outputs(result json.RawMessage) (lead, rhythm string, err error) {
	var all map[string]any
	if err := json.Unmarshal(result, &all); err != nil {
		return "", "", fail(CodeOutputs, "unexpected result")
	}
	find := func(words ...string) string {
		found := []string{}
		for name, value := range all {
			address, ok := value.(string)
			if ok && slices.ContainsFunc(words, func(word string) bool { return strings.Contains(strings.ToLower(name), word) }) {
				found = append(found, address)
			}
		}
		if len(found) != 1 {
			return ""
		}
		return found[0]
	}
	lead, rhythm = find("lead", "solo"), find("rhythm")
	if lead == "" || rhythm == "" || lead == rhythm {
		return "", "", fail(CodeOutputs, "%d results without clear names", len(all))
	}
	return lead, rhythm, nil
}

func (c *Client) download(ctx context.Context, raw, path string, limit int64) error {
	address, err := c.fileURL(raw)
	if err != nil {
		return fail(CodeFailed, "%w", err)
	}
	ctx, cancel := context.WithTimeout(ctx, 15*time.Minute)
	defer cancel()
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, address, nil)
	if err != nil {
		return fail(CodeFailed, "unusable address for a result")
	}
	response, err := c.http.Do(request)
	if err != nil {
		return fail(CodeUnreachable, "download: %w", withoutURL(err))
	}
	defer response.Body.Close()
	switch response.StatusCode {
	case http.StatusOK:
	case http.StatusNotFound, http.StatusGone:
		return fail(CodeFailed, "download: %s", response.Status) // it isn't kept for ever
	default:
		return fail(CodeUnreachable, "download: %s", response.Status)
	}
	file, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	n, err := io.Copy(file, io.LimitReader(response.Body, limit+1))
	if err := errors.Join(withoutURL(err), file.Close()); err != nil {
		return fail(CodeUnreachable, "download: %w", err)
	}
	if n > limit {
		return fail(CodeFailed, "a result is too large")
	}
	return nil
}

// Delete removes the job and its results from the service.
func (c *Client) Delete(ctx context.Context, key, id string) error {
	if !jobPattern.MatchString(id) {
		return fail(CodeFailed, "bad job ID")
	}
	status, err := c.call(ctx, key, "DELETE", "/job/"+id, nil, nil)
	if status == http.StatusNotFound {
		return nil
	}
	return err
}
