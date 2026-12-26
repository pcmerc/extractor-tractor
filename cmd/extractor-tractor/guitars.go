package main

import (
	"context"
	"errors"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/pcmerc/extractor-tractor/internal/engine"
	"github.com/pcmerc/extractor-tractor/internal/media"
	"github.com/pcmerc/extractor-tractor/internal/musicai"
)

// cmdGuitars is the only command that sends music to somebody else's service, which
// is why it is one of its own.
func cmdGuitars(ctx context.Context, args []string) error {
	flags := newFlags("guitars", "-key-file FILE [options] FOLDER", "Split the guitar track in a folder that \"separate\" created into lead and rhythm.\n"+
		"This sends the guitar track to Music.AI, an outside service that charges your account there. Nothing else is sent.\n"+
		"\"separate\" already splits it by where it sounds, on this machine and for free.")
	var split guitarSplit
	keyFile := flags.String("key-file", "", "`file` with your API key for Music.AI")
	flags.StringVar(&split.workflow, "workflow", "", "short `name` of your workflow there; without it, your workflows are listed")
	flags.StringVar(&split.id, "job", "", "go on with the `job` of an earlier attempt, which is paid for already")
	flags.BoolVar(&split.force, "force", false, "replace the lead and rhythm tracks if they exist")
	rest, err := parse(flags, args)
	if err != nil {
		return err
	}
	if len(rest) != 1 || *keyFile == "" {
		flags.Usage()
		return errUsage
	}
	if split.key, err = readSecret(*keyFile); err != nil {
		return err
	}
	if split.tools, err = media.Find(); err != nil {
		return err
	}
	split.client = musicai.New(musicai.Address)
	return split.run(ctx, rest[0])
}

type guitarSplit struct {
	client            *musicai.Client
	tools             media.Tools
	key, workflow, id string
	force             bool
}

func (g guitarSplit) run(ctx context.Context, folder string) error {
	folder, err := filepath.Abs(folder)
	if err != nil {
		return err
	}
	var guitar string
	var format media.Format
	for _, name := range []string{"flac", "wav", "mp3"} { // the best first
		found, _ := media.FindFormat(name)
		path := filepath.Join(folder, "guitar."+found.Ext)
		if info, err := os.Stat(path); err == nil && info.Mode().IsRegular() {
			guitar, format = path, found
			break
		}
	}
	if guitar == "" {
		return fmt.Errorf("no guitar track in %s", folder)
	}
	target := filepath.Join(folder, partsFolder)
	names := []string{engine.GuitarLead, engine.GuitarRhythm}
	for _, name := range names {
		if path := filepath.Join(target, name+"."+format.Ext); !g.force {
			if _, err := os.Lstat(path); err == nil {
				return fmt.Errorf("%s exists already; use -force to replace it", path)
			}
		}
	}
	if g.workflow == "" && g.id == "" {
		return g.explain(ctx)
	}

	// ffmpeg may write only to a folder of its own, not to the user's.
	work, err := os.MkdirTemp(folder, ".partial-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(work)
	raw := filepath.Join(work, "samples.f32")
	const longest = 2 * time.Hour
	length, err := g.tools.Decode(ctx, guitar, raw, longest)
	if err != nil {
		return err
	}
	if g.id == "" {
		fmt.Fprintf(os.Stderr, "Sending the guitar track to Music.AI, for about $%.2f on your account\n", length.Minutes()*musicai.PerMinute)
	}
	answer := func(name string) string { return filepath.Join(work, name+".answer") }
	err = g.client.Split(ctx, g.key, musicai.Job{
		Workflow: g.workflow, Input: guitar, Type: format.ContentType, Lead: answer(names[0]), Rhythm: answer(names[1]), MaxFile: 2 << 30, ID: g.id,
		Started: func(id string) error { g.id = id; return nil },
		Stage: func(stage string) {
			fmt.Fprintln(os.Stderr, map[string]string{
				musicai.StageSending: "  sending", musicai.StageSplitting: "  waiting for Music.AI", musicai.StageReceiving: "  receiving",
			}[stage])
		},
	})
	if err != nil {
		return g.again(err)
	}
	for _, name := range names {
		got, err := g.tools.Decode(ctx, answer(name), raw, longest)
		if err == nil && math.Abs((got-length).Seconds()) > 1 {
			err = fmt.Errorf("it lasts %v instead of %v", got, length)
		}
		if err != nil {
			return g.again(&musicai.Error{Code: musicai.CodeAudio, Cause: err})
		}
		if err := g.tools.Encode(ctx, raw, filepath.Join(work, name+"."+format.Ext), format); err != nil {
			return g.again(err)
		}
	}
	if err := os.Mkdir(target, 0o755); err != nil && !errors.Is(err, os.ErrExist) {
		return g.again(err)
	}
	for _, name := range names {
		path := filepath.Join(target, name+"."+format.Ext)
		if err := os.Rename(filepath.Join(work, filepath.Base(path)), path); err != nil {
			return g.again(err)
		}
		fmt.Println(path)
	}
	if err := g.client.Delete(ctx, g.key, g.id); err != nil {
		fmt.Fprintf(os.Stderr, "The finished job %s couldn't be deleted at Music.AI: %v\n", g.id, err)
	}
	return nil
}

// again tells how to go on without paying twice.
func (g guitarSplit) again(err error) error {
	if g.id == "" {
		return err
	}
	return fmt.Errorf("%w\nThis attempt is paid for. To go on with it, add: -job %s", err, g.id)
}

// explain lists the workflows to choose from.
func (g guitarSplit) explain(ctx context.Context) error {
	workflows, err := g.client.Workflows(ctx, g.key)
	if err != nil {
		return err
	}
	if len(workflows) == 0 {
		return errors.New("you have no workflow at Music.AI yet: make one there with the module \"Guitar Parts\", whose outputs are named \"lead\" and \"rhythm\"")
	}
	var list strings.Builder
	for _, one := range workflows {
		fmt.Fprintf(&list, "\n  -workflow %s  (%q)", one.Slug, one.Name)
	}
	return fmt.Errorf("nothing was sent. Choose one of your workflows at Music.AI:%s", list.String())
}
