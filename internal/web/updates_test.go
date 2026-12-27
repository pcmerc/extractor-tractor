package web

import (
	"context"
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/pcmerc/extractor-tractor/internal/engine"
	"github.com/pcmerc/extractor-tractor/internal/enginetest"
	"github.com/pcmerc/extractor-tractor/internal/store"
)

// older separates songs like a version that knew nothing about updates.
type older struct {
	engine.Backend
	update func(context.Context) error // instead of the update, if there is one
}

func (o older) Separate(ctx context.Context, req engine.Request, progress func(engine.Progress)) (engine.Result, error) {
	result, err := o.Backend.Separate(ctx, req, progress)
	for _, part := range result.Parts {
		for _, format := range req.Formats {
			os.Remove(filepath.Join(req.OutDir, part.Name+"."+format.Ext))
		}
	}
	result.Analysis, result.Parts, result.Tuning, result.Sections = 0, nil, nil, nil
	return result, err
}

func (o older) Update(ctx context.Context, req engine.UpdateRequest, progress func(engine.Progress)) (engine.Result, error) {
	if o.update != nil {
		if err := o.update(ctx); err != nil {
			return engine.Result{}, err
		}
	}
	return o.Backend.Update(ctx, req, progress)
}

func (c *client) song(id string) jobView {
	c.app.t.Helper()
	var view jobView
	if status, data, _ := c.send("GET", "/api/jobs/"+id, nil, nil); status != http.StatusOK || json.Unmarshal(data, &view) != nil {
		c.app.t.Fatalf("got %d %s", status, data)
	}
	return view
}

// updated waits for the end of an update.
func (c *client) updated(id string) jobView {
	c.app.t.Helper()
	for range 300 {
		if view := c.song(id); view.Update == nil || view.Update.State == store.Failed {
			return view
		}
		time.Sleep(100 * time.Millisecond)
	}
	c.app.t.Fatal("the update did not finish")
	return jobView{}
}

func TestUpdateSong(t *testing.T) {
	a := start(t, older{Backend: enginetest.New(t, enginetest.Works)}, nil)
	alice, bob := a.user("alice"), a.user("bob")
	_, job := alice.upload(enginetest.Song(t, "mp3"), "old song.mp3")
	before := alice.wait(job.ID)
	path := "/api/jobs/" + job.ID
	if !before.Outdated || len(before.Parts) != 0 || before.Tuning != nil {
		t.Fatalf("got %+v", before)
	}

	// What the owner did with the song.
	if status, reply := alice.json("PUT", path+"/chords", map[string]any{"version": 0, "key": map[string]any{"root": 2, "minor": false}, "chords": []any{map[string]any{"start": 0, "root": 2, "kind": "maj"}}}); status != http.StatusOK {
		t.Fatalf("chords: %d %v", status, reply)
	}
	if status, reply := alice.json("PATCH", path+"/practice", map[string]any{"sections": []any{map[string]any{"name": "Mine", "start": 1, "end": 2}}}); status != http.StatusNoContent {
		t.Fatalf("sections: %d %v", status, reply)
	}
	alice.json("PUT", path+"/keep", nil)
	_, reply := alice.json("POST", path+"/share", nil)
	_, secret, _ := strings.Cut(reply["link"].(string), "/#/shared/")
	mine := alice.song(job.ID)

	var guest jobView
	_, data, _ := bob.send("GET", "/api/shared/"+secret, nil, nil)
	if json.Unmarshal(data, &guest); guest.ID == "" || guest.Outdated || guest.Update != nil {
		t.Errorf("behind the link: %s", data)
	}
	if status, _ := bob.json("POST", path+"/update", nil); status != http.StatusNotFound {
		t.Errorf("bob: got %d", status)
	}
	if status, _ := a.client().json("POST", "/api/updates", nil); status != http.StatusUnauthorized {
		t.Errorf("nobody: got %d", status)
	}
	if _, reply := bob.json("POST", "/api/updates", nil); reply["songs"] != 0.0 {
		t.Errorf("bob updated %v", reply)
	}

	if status, reply := alice.json("POST", path+"/update", nil); status != http.StatusAccepted || reply["state"] == "" {
		t.Fatalf("got %d %v", status, reply)
	}
	after := alice.updated(job.ID)
	if after.Outdated || after.Update != nil || len(after.Parts) != 2 || after.Tuning == nil || len(after.Suggested) != 2 {
		t.Errorf("got %+v", after)
	}
	if !after.Corrected || !reflect.DeepEqual(after.Chords, mine.Chords) || !reflect.DeepEqual(after.Practice, mine.Practice) || !after.Kept || !after.Shared || !reflect.DeepEqual(after.Stems, mine.Stems) {
		t.Errorf("something got lost:\n%+v\n%+v", mine, after)
	}
	if status, data, _ := bob.send("GET", "/api/shared/"+secret+"/stems/guitar-middle.mp3", nil, nil); status != http.StatusOK || len(data) < 1000 {
		t.Errorf("new track: %d with %d bytes", status, len(data))
	}
	if left, _ := filepath.Glob(filepath.Join(a.server.dir, job.ID, "update*")); len(left) != 0 {
		t.Errorf("left behind: %v", left)
	}
	if status, _ := alice.json("POST", path+"/update", nil); status != http.StatusConflict {
		t.Errorf("again: got %d", status)
	}
}

func TestUpdateAllSongs(t *testing.T) {
	var tooOld atomic.Bool
	tooOld.Store(true)
	a := start(t, older{enginetest.New(t, enginetest.Works), func(context.Context) error {
		if tooOld.Load() {
			return &engine.Error{Code: engine.CodeOutdated}
		}
		return nil
	}}, func(c *Config) { c.Quota.Stored = 3 })
	alice := a.user("alice")
	song := enginetest.Song(t, "mp3")
	var ids []string
	for range 2 {
		_, job := alice.upload(song, "song.mp3")
		alice.wait(job.ID)
		ids = append(ids, job.ID)
	}
	if status, reply := alice.json("POST", "/api/updates", nil); status != http.StatusAccepted || reply["songs"] != 2.0 {
		t.Fatalf("got %d %v", status, reply)
	}
	for _, id := range ids {
		if view := alice.updated(id); view.Update == nil || view.Update.Error != engine.Message(engine.CodeOutdated) || !view.Outdated {
			t.Errorf("with an old engine: %+v", view)
		}
	}
	// Those that failed need a click of their own, and there is a limit per day.
	if _, reply := alice.json("POST", "/api/updates", nil); reply["songs"] != 0.0 {
		t.Errorf("got %v", reply)
	}
	tooOld.Store(false)
	if status, _ := alice.json("POST", "/api/jobs/"+ids[0]+"/update", nil); status != http.StatusAccepted {
		t.Errorf("another try: got %d", status)
	}
	if view := alice.updated(ids[0]); view.Outdated || view.Update != nil {
		t.Errorf("another try: %+v", view)
	}
	if status, _ := alice.json("POST", "/api/jobs/"+ids[1]+"/update", nil); status != http.StatusTooManyRequests {
		t.Errorf("fourth of three: got %d", status)
	}
}

func TestDeleteWhileUpdating(t *testing.T) {
	started, stopped := make(chan struct{}), make(chan struct{})
	a := start(t, older{enginetest.New(t, enginetest.Works), func(ctx context.Context) error {
		close(started)
		<-ctx.Done()
		close(stopped)
		return ctx.Err()
	}}, nil)
	alice := a.user("alice")
	_, job := alice.upload(enginetest.Song(t, "mp3"), "song.mp3")
	alice.wait(job.ID)
	alice.json("POST", "/api/jobs/"+job.ID+"/update", nil)
	<-started
	if view := alice.song(job.ID); view.State != store.Done || view.Update == nil || view.Update.State != store.Running {
		t.Errorf("got %+v", view)
	}
	if status, _ := alice.json("DELETE", "/api/jobs/"+job.ID, nil); status != http.StatusNoContent {
		t.Errorf("delete: got %d", status)
	}
	select {
	case <-stopped:
	case <-time.After(10 * time.Second):
		t.Fatal("the update goes on")
	}
	for range 50 {
		if _, err := os.Stat(filepath.Join(a.server.dir, job.ID)); os.IsNotExist(err) {
			return
		}
		time.Sleep(100 * time.Millisecond)
	}
	t.Error("files are still there")
}
