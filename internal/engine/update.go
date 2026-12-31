package engine

import (
	"context"
	"errors"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"time"

	"github.com/pcmerc/extractor-tractor/internal/catalog"
	"github.com/pcmerc/extractor-tractor/internal/httpx"
)

// Songs that an older engine separated lack what newer ones find out. All of that
// comes from the stems, so there is no need for the original recording, or for the
// model that made them.

// newTracks lists what an update writes.
func newTracks(result Result, _ catalog.Model) []string {
	return result.tracks(catalog.Model{})
}

// check refuses requests that lack a stem.
func (r UpdateRequest) check() error {
	if len(r.Tracks) != len(r.Model.Stems) || len(r.Tracks) == 0 {
		return fail(CodeFailed, "got %d tracks for an update, want %d", len(r.Tracks), len(r.Model.Stems))
	}
	for _, stem := range r.Model.Stems {
		if r.Tracks[stem] == "" {
			return fail(CodeFailed, "no %s track for an update", stem)
		}
	}
	return nil
}

// Update implements Backend.
func (l *Local) Update(ctx context.Context, req UpdateRequest, progress func(Progress)) (Result, error) {
	if err := req.check(); err != nil {
		return Result{}, err
	}
	outDir, err := filepath.Abs(req.OutDir)
	if err != nil {
		return Result{}, err
	}
	done, err := l.slot(ctx)
	if err != nil {
		return Result{}, err
	}
	defer done()
	decoded, made, clean, err := l.workspace()
	if err != nil {
		return Result{}, err
	}
	defer clean()

	job := struct {
		Tracks map[string]string `json:"tracks"`
		Out    string            `json:"out"`
		Bars   *weights          `json:"bars"`
	}{map[string]string{}, made, l.bars()}
	var duration time.Duration
	for i, stem := range req.Model.Stems {
		progress(Progress{StageDecoding, float64(i) / float64(len(req.Model.Stems))})
		path, err := filepath.Abs(req.Tracks[stem])
		if err != nil {
			return Result{}, err
		}
		job.Tracks[stem] = filepath.Join(decoded, stem+".f32")
		length, err := l.tools.Decode(ctx, path, job.Tracks[stem], req.MaxDuration)
		if err != nil {
			return Result{}, decodeError(ctx, err)
		}
		duration = max(duration, length)
	}
	result, _, err := l.runScript(ctx, job, req.Model, made, 10*time.Minute+5*duration, progress)
	if err != nil {
		return Result{}, err
	}
	result.Seconds = duration.Seconds()
	if err := l.encode(ctx, made, outDir, newTracks(result, req.Model), req.Formats, progress); err != nil {
		return Result{}, err
	}
	return result, nil
}

// Update implements Backend.
func (r *Remote) Update(ctx context.Context, req UpdateRequest, progress func(Progress)) (Result, error) {
	result, err := r.update(ctx, req, progress)
	if err != nil && ctx.Err() != nil {
		err = ctx.Err()
	}
	return result, err
}

func (r *Remote) update(ctx context.Context, req UpdateRequest, progress func(Progress)) (Result, error) {
	if err := req.check(); err != nil {
		return Result{}, err
	}
	id, err := r.sendTracks(ctx, req, progress)
	if err != nil {
		return Result{}, err
	}
	return r.collect(ctx, id, req.OutDir, req.Model, req.Formats, req.MaxDuration, newTracks, progress)
}

func (r *Remote) sendTracks(ctx context.Context, req UpdateRequest, progress func(Progress)) (string, error) {
	total := int64(0)
	for _, path := range req.Tracks {
		info, err := os.Stat(path)
		if err != nil {
			return "", err
		}
		total += info.Size()
	}
	reader, writer := io.Pipe()
	form := multipart.NewWriter(writer)
	written := make(chan struct{})
	defer func() {
		// Ends the function below if the engine didn't read everything.
		reader.CloseWithError(errors.New("the request is over"))
		<-written
	}()
	go func() {
		defer close(written)
		writer.CloseWithError(func() error {
			sent := int64(0)
			for _, stem := range req.Model.Stems {
				part, err := form.CreateFormFile(stem, stem)
				if err != nil {
					return err
				}
				file, err := os.Open(req.Tracks[stem])
				if err != nil {
					return err
				}
				before := sent
				n, err := io.Copy(part, &counting{Reader: file, report: func(n int64) {
					progress(Progress{StageSending, min(float64(before+n)/float64(max(total, 1)), 1)})
				}})
				sent += n
				file.Close()
				if err != nil {
					return err
				}
			}
			return form.Close()
		}())
	}()
	query := url.Values{"model": {req.Model.ID}, "formats": {formatNames(req.Formats)}}
	response, err := r.do(ctx, "POST", "/v1/updates", query, reader, -1, form.FormDataContentType())
	if err != nil {
		return "", &Error{Code: CodeUnreachable, Cause: err}
	}
	defer response.Body.Close()
	if response.StatusCode == http.StatusNotFound || response.StatusCode == http.StatusMethodNotAllowed {
		return "", fail(CodeOutdated, "engine answered %s", response.Status)
	}
	return created(response)
}

func (s *Server) createUpdate(w http.ResponseWriter, r *http.Request) {
	tracks := map[string]string{}
	s.start(w, r, func(job *serverJob) error {
		// The stems are larger than the recording they came from, but every one of
		// them is limited by the longest song that this engine accepts.
		limit := trackLimit(s.limits.MaxDuration)
		r.Body = io.NopCloser(httpx.Body(w, r, int64(len(job.model.Stems))*(limit+1<<10)))
		form, err := r.MultipartReader()
		if err != nil {
			return err
		}
		for {
			part, err := form.NextPart()
			if err == io.EOF {
				break
			}
			if err != nil {
				return err
			}
			i := slices.Index(job.model.Stems, part.FormName())
			if i < 0 || tracks[job.model.Stems[i]] != "" {
				return errors.New("unexpected track")
			}
			stem := job.model.Stems[i] // our own name, not the client's
			path := filepath.Join(job.dir, "track-"+stem)
			file, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
			if err != nil {
				return err
			}
			n, err := io.Copy(file, io.LimitReader(part, limit+1))
			if err = errors.Join(err, file.Close()); err != nil {
				return err
			}
			if n > limit {
				return httpx.ErrTooLarge
			}
			tracks[stem] = path
		}
		if len(tracks) != len(job.model.Stems) {
			return fmt.Errorf("got %d tracks, want %d", len(tracks), len(job.model.Stems))
		}
		return nil
	}, func(ctx context.Context, job *serverJob, progress func(Progress)) (Result, error) {
		defer func() {
			for _, path := range tracks {
				os.Remove(path)
			}
		}()
		return s.backend.Update(ctx, UpdateRequest{
			Tracks: tracks, OutDir: filepath.Join(job.dir, "stems"), Model: job.model, Formats: job.formats, MaxDuration: s.limits.MaxDuration,
		}, progress)
	})
}
