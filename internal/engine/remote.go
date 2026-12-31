package engine

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/pcmerc/extractor-tractor/internal/catalog"
	"github.com/pcmerc/extractor-tractor/internal/httpx"
	"github.com/pcmerc/extractor-tractor/internal/media"
)

// Remote sends songs to an engine server on another machine.
type Remote struct {
	base   *url.URL
	token  string
	client *http.Client
	poll   time.Duration
}

// How long the engine may be unreachable, mid-job, before we give up on it.
const patience = 90 * time.Second

// NewRemote returns a client for the engine at address.
func NewRemote(address, token string, insecure bool) (*Remote, error) {
	base, err := httpx.CheckURL(address, insecure)
	if err != nil {
		return nil, err
	}
	if token == "" {
		return nil, errors.New("a remote engine needs a token")
	}
	transport := http.DefaultTransport.(*http.Transport).Clone()
	transport.ResponseHeaderTimeout = 60 * time.Second
	return &Remote{
		base: base, token: token, poll: time.Second,
		client: &http.Client{
			Transport: transport,
			// Following a redirect could hand the token to another host.
			CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
		},
	}, nil
}

func (r *Remote) do(ctx context.Context, method, path string, query url.Values, body io.Reader, size int64, contentType string) (*http.Response, error) {
	target := *r.base
	target.Path += path
	target.RawQuery = query.Encode()
	req, err := http.NewRequestWithContext(ctx, method, target.String(), body)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+r.token)
	if body != nil {
		req.ContentLength = size
		req.Header.Set("Content-Type", contentType)
	}
	return r.client.Do(req)
}

// refusal turns an unexpected response into an *Error.
func refusal(response *http.Response) error {
	var body struct {
		Error string `json:"error"`
	}
	json.NewDecoder(io.LimitReader(response.Body, 4<<10)).Decode(&body)
	code := body.Error
	if _, known := messages[code]; !known {
		code = CodeUnreachable
	}
	if response.StatusCode == http.StatusNotFound {
		code = CodeInterrupted // the engine restarted and forgot the job
	}
	return fail(code, "engine answered %s", response.Status)
}

// call makes a request with a small JSON answer.
func (r *Remote) call(ctx context.Context, method, path string, into any) error {
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	response, err := r.do(ctx, method, path, nil, nil, 0, "")
	if err != nil {
		return &Error{Code: CodeUnreachable, Cause: err}
	}
	defer response.Body.Close()
	if response.StatusCode >= 300 {
		return refusal(response)
	}
	if into == nil {
		return nil
	}
	if err := json.NewDecoder(io.LimitReader(response.Body, maxResult)).Decode(into); err != nil {
		return &Error{Code: CodeUnreachable, Cause: err}
	}
	return nil
}

// Check implements Backend.
func (r *Remote) Check(ctx context.Context) error { return r.call(ctx, "GET", "/v1/health", nil) }

// Separate implements Backend.
func (r *Remote) Separate(ctx context.Context, req Request, progress func(Progress)) (Result, error) {
	result, err := r.separate(ctx, req, progress)
	if err != nil && ctx.Err() != nil {
		err = ctx.Err()
	}
	return result, err
}

func (r *Remote) separate(ctx context.Context, req Request, progress func(Progress)) (Result, error) {
	id, err := r.send(ctx, req, progress)
	if err != nil {
		return Result{}, err
	}
	return r.collect(ctx, id, req.OutDir, req.Model, req.Formats, req.MaxDuration, Result.tracks, progress)
}

// collect waits for a job and fetches the files that wanted lists.
func (r *Remote) collect(ctx context.Context, id, outDir string, model catalog.Model, formats []media.Format, maxDuration time.Duration,
	wanted func(Result, catalog.Model) []string, progress func(Progress)) (Result, error) {
	path := "/v1/jobs/" + url.PathEscape(id)
	// Free the engine's disk, or stop its work, whatever happens here.
	defer r.call(context.WithoutCancel(ctx), "DELETE", path, nil)

	status, err := r.wait(ctx, path, progress)
	if err != nil {
		return Result{}, err
	}
	if err := status.Result.validate(model); err != nil {
		return Result{}, fail(CodeFailed, "engine result: %w", err)
	}
	tracks := wanted(*status.Result, model)
	total := float64(max(len(tracks)*len(formats), 1))
	done := 0.0
	for _, name := range tracks {
		for _, format := range formats {
			progress(Progress{StageReceiving, done / total})
			if err := r.fetch(ctx, path, name+"."+format.Ext, outDir, trackLimit(maxDuration)); err != nil {
				return Result{}, err
			}
			done++
		}
	}
	progress(Progress{StageReceiving, 1})
	return *status.Result, nil
}

// trackLimit is the size of uncompressed audio of the longest allowed song. No track
// is larger than that.
func trackLimit(longest time.Duration) int64 {
	return int64((longest.Seconds()+10)*media.SampleRate*8) + 1<<20
}

func (r *Remote) send(ctx context.Context, req Request, progress func(Progress)) (string, error) {
	file, err := os.Open(req.Input)
	if err != nil {
		return "", err
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil {
		return "", err
	}
	query := url.Values{"model": {req.Model.ID}, "formats": {formatNames(req.Formats)}}
	reader := &counting{Reader: file, report: func(n int64) {
		progress(Progress{StageSending, float64(n) / float64(max(info.Size(), 1))})
	}}
	response, err := r.do(ctx, "POST", "/v1/jobs", query, reader, info.Size(), "application/octet-stream")
	if err != nil {
		return "", &Error{Code: CodeUnreachable, Cause: err}
	}
	defer response.Body.Close()
	return created(response)
}

func formatNames(formats []media.Format) string {
	names := make([]string, len(formats))
	for i, format := range formats {
		names[i] = format.Name
	}
	return strings.Join(names, ",")
}

// created reads the ID of a new job.
func created(response *http.Response) (string, error) {
	if response.StatusCode != http.StatusCreated {
		return "", refusal(response)
	}
	var created struct {
		ID string `json:"id"`
	}
	if err := json.NewDecoder(io.LimitReader(response.Body, 4<<10)).Decode(&created); err != nil || created.ID == "" {
		return "", fail(CodeUnreachable, "engine gave no job ID")
	}
	return created.ID, nil
}

func (r *Remote) wait(ctx context.Context, path string, progress func(Progress)) (Status, error) {
	lastContact := time.Now()
	for {
		var status Status
		err := r.call(ctx, "GET", path, &status)
		switch {
		case err == nil:
			lastContact = time.Now()
		case ctx.Err() != nil:
			return status, ctx.Err()
		case Code(err) != CodeUnreachable || time.Since(lastContact) > patience:
			return status, err
		}
		if err == nil {
			switch status.State {
			case "done":
				if status.Result == nil {
					return status, fail(CodeFailed, "engine finished without a result")
				}
				return status, nil
			case "failed":
				return status, fail(Code(&Error{Code: status.Error}), "engine reported %q", status.Error)
			}
			switch p := status.Progress; p.Stage {
			case StageDecoding, StageLoading, StageSeparating, StageAnalysing, StageEncoding:
				progress(Progress{p.Stage, min(max(p.Fraction, 0), 1)})
			}
		}
		select {
		case <-ctx.Done():
			return status, ctx.Err()
		case <-time.After(r.poll):
		}
	}
}

func (r *Remote) fetch(ctx context.Context, path, name, outDir string, limit int64) error {
	response, err := r.do(ctx, "GET", path+"/files/"+name, nil, nil, 0, "")
	if err != nil {
		return &Error{Code: CodeUnreachable, Cause: err}
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		return refusal(response)
	}
	file, err := os.Create(filepath.Join(outDir, name))
	if err != nil {
		return err
	}
	n, err := io.Copy(file, io.LimitReader(response.Body, limit+1))
	if err = errors.Join(err, file.Close()); err != nil {
		return &Error{Code: CodeUnreachable, Cause: err}
	}
	if n > limit {
		return fail(CodeFailed, "engine sent too much data for %s", name)
	}
	return nil
}

type counting struct {
	io.Reader
	n      int64
	report func(int64)
}

func (c *counting) Read(p []byte) (int, error) {
	n, err := c.Reader.Read(p)
	c.n += int64(n)
	c.report(c.n)
	return n, err
}
